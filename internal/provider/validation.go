package provider

import (
	"context"
	"fmt"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
	"github.com/bpolly/terraform-provider-ucremote/internal/model"
)

// plannedCommand is a command found in planned configuration together with
// the attribute path it came from (for precise diagnostics).
type plannedCommand struct {
	Path    path.Path
	Command client.Command
	// EntityKnown is false when entity_id is unknown at plan time.
	EntityKnown bool
}

// validationContext describes the owning activity/macro.
type validationContext struct {
	// Members is the planned entity membership; nil when unknown.
	Members []string
	// MembersAuthoritative is true for activity/macro resources (they own the
	// membership). Sub-resources only see the live membership, which the
	// activity resource may still be changing in this apply.
	MembersAuthoritative bool
	// Live is the current included_entities of the owner (nil on create).
	Live []client.IncludedEntity
	// LiveKeys are command keys already accepted by Core on the owner.
	LiveKeys map[string]bool
	Kind     string // "activity" or "macro"
}

var entityCache sync.Map // *client.Client -> *sync.Map(entity id -> *client.Entity or nil)

func (d *providerData) entity(ctx context.Context, id string) (*client.Entity, error) {
	m, _ := entityCache.LoadOrStore(d.client, &sync.Map{})
	cache := m.(*sync.Map)
	if v, ok := cache.Load(id); ok {
		e, _ := v.(*client.Entity)
		return e, nil
	}
	e, err := d.client.GetEntity(ctx, id)
	if err != nil && !client.IsNotFound(err) {
		return nil, err
	}
	if client.IsNotFound(err) {
		e = nil
	}
	cache.Store(id, e)
	return e, nil
}

// validateCommands validates planned commands against entity-advertised
// commands. Rules (ported from uc-config adapter.validateCommands):
//   - the entity must be a member of the owning activity/macro;
//   - commands already live byte-for-byte are not re-validated;
//   - commands on entities being added in this same apply are never a plan
//     failure: they are checked against other activities' metadata when
//     available and reported as warnings, else left to Core during apply;
//   - selection parameters accept any non-empty string when the entity
//     publishes no list (Onkyo).
func validateCommands(ctx context.Context, d *providerData, vc validationContext, cmds []plannedCommand, diags *diag.Diagnostics) {
	if d == nil || d.client == nil || len(cmds) == 0 {
		return
	}
	members := map[string]bool{}
	for _, id := range vc.Members {
		members[id] = true
	}
	live := map[string]client.IncludedEntity{}
	for _, e := range vc.Live {
		live[e.EntityID] = e
	}
	var catalog map[string]client.CommandMetadata
	for _, pc := range cmds {
		c := pc.Command
		if !pc.EntityKnown || c.EntityID == "" {
			continue
		}
		if vc.LiveKeys[model.CommandKey(c)] {
			continue
		}
		if vc.Members != nil && !members[c.EntityID] {
			if vc.MembersAuthoritative {
				diags.AddAttributeError(pc.Path.AtName("entity_id"), "Entity not in "+vc.Kind,
					fmt.Sprintf("Command %s targets %q, which is not in this %s's entity_ids. Add it to entity_ids.", c.CmdID, c.EntityID, vc.Kind))
			}
			// Sub-resource: the activity resource may add it in this apply.
			continue
		}
		inc, isLive := live[c.EntityID]
		newMember := !isLive
		if !isLive && !vc.MembersAuthoritative && vc.Members != nil {
			// Sub-resource and the entity is not a live member: defer.
			continue
		}
		e, err := d.entity(ctx, c.EntityID)
		if err != nil {
			diags.AddError("Cannot read entity metadata", err.Error())
			return
		}
		info := &model.EntityInfo{EntityID: c.EntityID, Exists: e != nil, Entity: e}
		if e != nil {
			info.SimpleCommands = e.SimpleCommands()
		}
		if isLive {
			info.Available = inc.Available
			info.EntityCommands = inc.EntityCommands
			if inc.SimpleCommands != nil {
				info.SimpleCommands = inc.SimpleCommands
			}
		} else {
			idx, err := d.includedIndex(ctx)
			if err != nil {
				diags.AddError("Cannot read command metadata", err.Error())
				return
			}
			if x, ok := idx[c.EntityID]; ok {
				info.EntityCommands = x.EntityCommands
				if x.SimpleCommands != nil {
					info.SimpleCommands = x.SimpleCommands
				}
			}
		}
		if catalog == nil {
			catalog, err = d.client.CommandCatalog(ctx)
			if err != nil {
				diags.AddError("Cannot read command catalog", err.Error())
				return
			}
		}
		res := model.ValidateCommand(c, info, catalog)
		switch res.Outcome {
		case model.Invalid:
			if newMember && info.Exists {
				diags.AddAttributeWarning(pc.Path, "Command could not be verified",
					res.Message+". The entity is being added to this "+vc.Kind+" in the same apply, so the remote validates it during apply.")
			} else {
				diags.AddAttributeError(pc.Path, "Invalid command", res.Message)
			}
		case model.Deferred, model.Valid:
		}
	}
}

// liveCommandKeys collects every command already stored on an activity or
// macro (sequences, buttons, pages), excluding included_entities metadata.
func liveCommandKeys(a *client.Activity, m *client.Macro) map[string]bool {
	keys := map[string]bool{}
	add := func(c *client.Command) {
		if c != nil {
			keys[model.CommandKey(*c)] = true
		}
	}
	if a != nil {
		if s := a.Options.Sequences; s != nil {
			for _, st := range append(append([]client.Step{}, s.On...), s.Off...) {
				add(st.Command)
			}
		}
		for _, b := range a.Options.ButtonMapping {
			add(b.ShortPress)
			add(b.LongPress)
		}
		if ui := a.Options.UserInterface; ui != nil {
			for _, p := range ui.Pages {
				for _, it := range p.Items {
					add(it.Command)
				}
			}
		}
	}
	if m != nil {
		for _, st := range m.Options.Sequence {
			add(st.Command)
		}
	}
	return keys
}

func stepCommands(base path.Path, steps []stepModel) []plannedCommand {
	var out []plannedCommand
	for i, s := range steps {
		if s.Command == nil {
			continue
		}
		if pc, ok := toPlanned(base.AtListIndex(i).AtName("command"), s.Command); ok {
			out = append(out, pc)
		}
	}
	return out
}

func toPlanned(p path.Path, c *commandModel) (plannedCommand, bool) {
	if c == nil || c.CmdID.IsUnknown() || c.Params.IsUnknown() {
		return plannedCommand{}, false
	}
	api, err := commandToAPI(c)
	if err != nil {
		return plannedCommand{}, false
	}
	return plannedCommand{Path: p, Command: *api, EntityKnown: !c.EntityID.IsUnknown() && !c.EntityID.IsNull()}, true
}
