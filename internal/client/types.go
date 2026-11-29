package client

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// The Core API mixes free-form parameter maps into otherwise typed objects.
// These hand-written wire types decode with json.Number so that numeric
// parameters round-trip exactly (50 stays 50, never 50.0).

// Command is an entity command as used in sequences, button mappings and
// page items.
type Command struct {
	EntityID string         `json:"entity_id,omitempty"`
	CmdID    string         `json:"cmd_id"`
	Params   map[string]any `json:"params,omitempty"`
}

// Step is one entry of an activity on/off sequence or a macro sequence.
type Step struct {
	Type    string   `json:"type"`
	Command *Command `json:"command,omitempty"`
	Delay   *int64   `json:"delay,omitempty"`
}

// IncludedEntity is the read-only view of an activity/macro member entity.
type IncludedEntity struct {
	EntityID       string            `json:"entity_id"`
	EntityType     string            `json:"entity_type,omitempty"`
	Name           map[string]string `json:"name,omitempty"`
	Available      *bool             `json:"available,omitempty"`
	EntityCommands []string          `json:"entity_commands,omitempty"`
	SimpleCommands []string          `json:"simple_commands,omitempty"`
}

// TouchSlider is the Remote 3 touch slider configuration of an activity.
type TouchSlider struct {
	Enabled bool `json:"enabled"`
	Target  *struct {
		EntityID string  `json:"entity_id"`
		Feature  *string `json:"feature,omitempty"`
	} `json:"target,omitempty"`
}

// VoiceAssistant is the activity voice assistant override.
type VoiceAssistant struct {
	Target *struct {
		EntityID  string  `json:"entity_id"`
		ProfileID *string `json:"profile_id,omitempty"`
	} `json:"target,omitempty"`
}

// Sequences holds activity on/off sequences.
type Sequences struct {
	On  []Step `json:"on,omitempty"`
	Off []Step `json:"off,omitempty"`
}

// ButtonMapping is a physical button mapping of an activity.
type ButtonMapping struct {
	Button     string   `json:"button"`
	ShortPress *Command `json:"short_press,omitempty"`
	LongPress  *Command `json:"long_press,omitempty"`
}

// GridSize is the page grid size.
type GridSize struct {
	Width  int64 `json:"width"`
	Height int64 `json:"height"`
}

// Location is a 0-based grid location.
type Location struct {
	X int64 `json:"x"`
	Y int64 `json:"y"`
}

// ItemSize is the size of a page item; Core defaults to 1x1.
type ItemSize struct {
	Width  *int64 `json:"width,omitempty"`
	Height *int64 `json:"height,omitempty"`
}

// ItemSelect references a select entity on a page.
type ItemSelect struct {
	SelectID string `json:"select_id"`
	ShowName *bool  `json:"show_name,omitempty"`
}

// ItemSensor references a sensor entity on a page.
type ItemSensor struct {
	SensorID  string `json:"sensor_id"`
	ShowLabel *bool  `json:"show_label,omitempty"`
	ShowUnit  *bool  `json:"show_unit,omitempty"`
}

// Item is a user interface item on an activity page.
type Item struct {
	Type          string      `json:"type"`
	Text          *string     `json:"text,omitempty"`
	Icon          *string     `json:"icon,omitempty"`
	MediaPlayerID *string     `json:"media_player_id,omitempty"`
	Select        *ItemSelect `json:"select,omitempty"`
	Sensor        *ItemSensor `json:"sensor,omitempty"`
	Command       *Command    `json:"command,omitempty"`
	Location      Location    `json:"location"`
	Size          *ItemSize   `json:"size,omitempty"`
}

// Page is an activity user interface page.
type Page struct {
	PageID string   `json:"page_id,omitempty"`
	Name   *string  `json:"name,omitempty"`
	Grid   GridSize `json:"grid"`
	Items  []Item   `json:"items"`
}

// Activity is the GET /activities/{id} response (subset).
type Activity struct {
	EntityID    string            `json:"entity_id"`
	Name        map[string]string `json:"name"`
	Icon        *string           `json:"icon,omitempty"`
	Description map[string]string `json:"description,omitempty"`
	Features    []string          `json:"features,omitempty"`
	Options     struct {
		Editable         *bool            `json:"editable,omitempty"`
		IncludedEntities []IncludedEntity `json:"included_entities,omitempty"`
		PreventSleep     *bool            `json:"prevent_sleep,omitempty"`
		ReadyCheck       *bool            `json:"ready_check,omitempty"`
		TouchSlider      *TouchSlider     `json:"touch_slider,omitempty"`
		VoiceAssistant   *VoiceAssistant  `json:"voice_assistant,omitempty"`
		Sequences        *Sequences       `json:"sequences,omitempty"`
		ButtonMapping    []ButtonMapping  `json:"button_mapping,omitempty"`
		UserInterface    *struct {
			Pages []Page `json:"pages,omitempty"`
		} `json:"user_interface,omitempty"`
	} `json:"options"`
}

// EntityIDs returns the activity's member entity IDs (from included_entities).
func (a *Activity) EntityIDs() []string { return includedIDs(a.Options.IncludedEntities) }

// Macro is the GET /macros/{id} response (subset).
type Macro struct {
	EntityID    string            `json:"entity_id"`
	Name        map[string]string `json:"name"`
	Icon        *string           `json:"icon,omitempty"`
	Description map[string]string `json:"description,omitempty"`
	Options     struct {
		Editable         *bool            `json:"editable,omitempty"`
		IncludedEntities []IncludedEntity `json:"included_entities,omitempty"`
		Sequence         []Step           `json:"sequence,omitempty"`
	} `json:"options"`
}

// EntityIDs returns the macro's member entity IDs.
func (m *Macro) EntityIDs() []string { return includedIDs(m.Options.IncludedEntities) }

func includedIDs(in []IncludedEntity) []string {
	out := make([]string, 0, len(in))
	for _, e := range in {
		if e.EntityID != "" {
			out = append(out, e.EntityID)
		}
	}
	return out
}

// Entity is a configured entity (GET /entities).
type Entity struct {
	EntityID      string            `json:"entity_id"`
	EntityType    string            `json:"entity_type"`
	IntegrationID string            `json:"integration_id"`
	DeviceClass   string            `json:"device_class,omitempty"`
	Name          map[string]string `json:"name"`
	Icon          string            `json:"icon,omitempty"`
	Features      []string          `json:"features,omitempty"`
	Enabled       *bool             `json:"enabled,omitempty"`
	Options       map[string]any    `json:"options,omitempty"`
	Attributes    map[string]any    `json:"attributes,omitempty"`
}

// SimpleCommands returns options.simple_commands, if published.
func (e *Entity) SimpleCommands() []string { return stringList(e.Options["simple_commands"]) }

// SourceList returns attributes.source_list and whether the entity publishes one.
func (e *Entity) SourceList() ([]string, bool) {
	v, ok := e.Attributes["source_list"]
	if !ok {
		return nil, false
	}
	if _, isList := v.([]any); !isList {
		return nil, false
	}
	return stringList(v), true
}

func stringList(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Integration is a configured integration instance.
type Integration struct {
	IntegrationID string            `json:"integration_id"`
	DriverID      string            `json:"driver_id"`
	Name          map[string]string `json:"name"`
	Enabled       bool              `json:"enabled"`
	DeviceState   string            `json:"device_state,omitempty"`
}

// Version is GET /pub/version.
type Version struct {
	Model      string `json:"model"`
	DeviceName string `json:"device_name"`
	Hostname   string `json:"hostname"`
	Address    string `json:"address"`
	API        string `json:"api"`
	Core       string `json:"core"`
	UI         string `json:"ui"`
	OS         string `json:"os"`
}

// CommandParam is one parameter definition in the entity command catalog.
type CommandParam struct {
	Param    string   `json:"param"`
	Type     string   `json:"type"`
	Optional *bool    `json:"optional,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Values   []any    `json:"values,omitempty"`
	Regex    *string  `json:"regex,omitempty"`
	Items    *struct {
		Source string `json:"source"`
		Field  string `json:"field"`
	} `json:"items,omitempty"`
}

// CommandMetadata is one entry of GET /cfg/entity/commands.
type CommandMetadata struct {
	ID     string         `json:"id"`
	CmdID  string         `json:"cmd_id"`
	Params []CommandParam `json:"params,omitempty"`
}

// Decode unmarshals JSON using json.Number for numbers.
func Decode(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
