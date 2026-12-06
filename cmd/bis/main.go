// Command bis validates scenario configuration and can export run metadata.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

func main() {
	configDir := flag.String("config", "config", "configuration directory")
	outputDir := flag.String("output", "", "directory for run.json and specs/<spec>/base.json")
	flag.Parse()
	log.SetFlags(0)
	if flag.NArg() != 0 {
		log.Fatal("usage: bis [-config directory] [-output directory]")
	}
	upstream, err := adapter.PinnedPresets()
	if err != nil {
		log.Fatal(err)
	}
	catalog, err := config.Load(os.DirFS(*configDir), upstream)
	if err != nil {
		log.Fatal(err)
	}
	for _, scenario := range catalog.Scenarios {
		for _, warning := range scenario.Warnings {
			log.Printf("warning: scenarios/%s.json: %s", scenario.Spec, warning)
		}
	}
	if *outputDir != "" {
		if err := catalog.WriteMetadata(*outputDir); err != nil {
			log.Fatal(err)
		}
	}
	if bridges := catalog.RunMetadata().SupersededBridges; len(bridges) != 0 {
		log.Printf("Review newly available defaults.siml and remove unused bridge values for %s", strings.Join(bridges, ", "))
	}
	fmt.Printf("Validated %d scenarios.\n", len(catalog.Scenarios))
}
