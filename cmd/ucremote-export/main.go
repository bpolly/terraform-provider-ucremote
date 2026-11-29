// Command ucremote-export reads a live remote (GET requests only) and writes
// Terraform configuration plus import blocks for every activity, macro,
// mapped button and activity page.
//
//	UC_HOST=http://192.0.2.10 UC_API_KEY=... ucremote-export -out ./remote
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/bpolly/terraform-provider-ucremote/internal/client"
	"github.com/bpolly/terraform-provider-ucremote/internal/export"
)

func main() {
	out := flag.String("out", ".", "output directory")
	host := flag.String("host", os.Getenv("UC_HOST"), "remote host (default $UC_HOST)")
	force := flag.Bool("force", false, "overwrite existing gen_*.tf files")
	flag.Parse()
	if err := run(*host, *out, *force); err != nil {
		fmt.Fprintln(os.Stderr, "ucremote-export:", err)
		os.Exit(1)
	}
}

func run(host, out string, force bool) error {
	key := os.Getenv("UC_API_KEY")
	if key == "" {
		return fmt.Errorf("UC_API_KEY is not set")
	}
	// The exporter never writes to the remote: the client refuses non-GET.
	c, err := client.New(client.Config{Host: host, APIKey: key, ReadOnly: true, Timeout: 60 * time.Second})
	if err != nil {
		return err
	}
	ctx := context.Background()
	v, err := c.Version(ctx)
	if err != nil {
		return err
	}
	snap, err := export.Load(ctx, c)
	if err != nil {
		return err
	}
	files, err := export.Generate(snap)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	if !force {
		for _, n := range names {
			p := filepath.Join(out, n)
			if _, err := os.Stat(p); err == nil {
				return fmt.Errorf("%s exists; use -force to overwrite", p)
			}
		}
	}
	for _, n := range names {
		p := filepath.Join(out, n)
		if err := os.WriteFile(p, files[n], 0o644); err != nil {
			return err
		}
	}
	buttons, pages := 0, 0
	for _, a := range snap.Activities {
		for _, b := range a.Options.ButtonMapping {
			if b.ShortPress != nil || b.LongPress != nil {
				buttons++
			}
		}
		if a.Options.UserInterface != nil {
			pages += len(a.Options.UserInterface.Pages)
		}
	}
	fmt.Printf("Exported from %s (core %s, api %s): %d activities, %d macros, %d buttons, %d pages -> %s\n",
		v.Model, v.Core, v.API, len(snap.Activities), len(snap.Macros), buttons, pages, out)
	return nil
}
