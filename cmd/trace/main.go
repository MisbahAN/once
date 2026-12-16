// Command trace plays the site's stories and saves their event logs, which the
// landing page's terminal panels replay.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/MisbahAN/once/internal/demo"
	"github.com/MisbahAN/once/internal/model"
)

type trace struct {
	demo.Story
	Lines []demo.Line `json:"lines"`
}

func main() {
	out := flag.String("out", "web/src/data/traces.json", "where to write the traces")
	flag.Parse()
	replay, err := model.Shipped()
	if err != nil {
		log.Fatal(err)
	}
	traces := make([]trace, 0, len(demo.Stories))
	for _, s := range demo.Stories {
		res, err := demo.Run(context.Background(), replay, s)
		if err != nil {
			log.Fatalf("%s: %v", s.Name, err)
		}
		traces = append(traces, trace{s, res.Lines})
	}
	data, err := json.MarshalIndent(traces, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("wrote", *out)
}
