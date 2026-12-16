// Command record plays the demo stories against a signed-in `claude` CLI and
// saves every model answer, so the site replays them without spending anything.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/MisbahAN/once/internal/demo"
	"github.com/MisbahAN/once/internal/model"
)

func main() {
	out := flag.String("out", "internal/model/recordings.json", "recordings file to write")
	flag.Parse()
	// Start empty so recordings for prompts that no longer exist are dropped.
	replay, err := model.NewReplay([]byte("[]"))
	if err != nil {
		log.Fatal(err)
	}
	rec := model.Recorder{Client: model.CLI{}, Replay: replay, Now: func() time.Time { return time.Now().UTC() }}
	for _, s := range demo.Stories {
		res, err := demo.Run(context.Background(), rec, s)
		if err != nil {
			log.Fatalf("%s: %v", s.Name, err)
		}
		for _, c := range res.Retro.Claims {
			if !c.Supported {
				fmt.Printf("%s: unsupported claim %q: %s\n", s.Name, c.Text, c.Problem)
			}
		}
		fmt.Println("recorded", s.Name)
	}
	data, err := replay.MarshalJSON()
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("wrote", *out)
}
