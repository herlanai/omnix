// Run with go run ./examples/quickstart. The default fixture is deterministic.
// Pass -model MODEL to let an OpenAI-compatible chat service choose calls.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/herlanai/omnix"
	"github.com/herlanai/omnix/model"
)

type Query struct {
	City string `json:"city" doc:"Shanghai or Shenzhen" enum:"Shanghai,Shenzhen"`
}

// The office names are local example data.
func lookup(_ context.Context, q Query) (string, error) {
	switch q.City {
	case "Shanghai":
		return "River Studio", nil
	case "Shenzhen":
		return "Garden Studio", nil
	default:
		return "", errors.New("unknown office")
	}
}

func main() {
	name := flag.String("model", "", "optional OpenAI model ID")
	base := flag.String("base-url", "", "optional compatible API prefix, e.g. http://127.0.0.1:8080/v1")
	flag.Parse()
	var m omnix.Model = omnix.ModelFunc(offline)
	if *name != "" {
		key := os.Getenv("OPENAI_API_KEY")
		if *base != "" {
			key = os.Getenv("OMNIX_API_KEY")
		} else if key == "" {
			log.Fatal("set OPENAI_API_KEY")
		}
		m = model.OpenAI(model.Config{APIKey: key, Model: *name, BaseURL: *base})
	}
	office := omnix.Define("lookup", "Find the local office name in a city.", lookup).Parallel()
	a, err := omnix.New(omnix.Config{Model: m, Tools: []omnix.Tool{office}, Limits: omnix.Limits{Steps: 4, Calls: 3}})
	if err != nil {
		log.Fatal(err)
	}
	r, err := a.Do(context.Background(), omnix.Task{Prompt: "Find the Shanghai office using lookup.", Require: []string{"lookup"}})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(r.Answer)
}

// A ModelFunc lets tests drive the same loop without credentials or HTTP.
func offline(_ context.Context, r omnix.Request) (omnix.Reply, error) {
	last := r.Messages[len(r.Messages)-1]
	if last.Role == "tool" {
		if last.Failed {
			return omnix.Reply{}, errors.New(last.Text)
		}
		return omnix.Reply{Text: "Shanghai: " + last.Text}, nil
	}
	return omnix.Reply{Calls: []omnix.Call{{ID: "one", Name: "lookup", Input: json.RawMessage(`{"city":"Shanghai"}`)}}}, nil
}
