package llm

import (
	"context"
	"encoding/json"
)

// Fake is a canned-answer Client for tests. It records the last request.
type Fake struct {
	Answer string
	Err    error
	Last   Request
}

func (f *Fake) Describe() string { return "fake" }

func (f *Fake) Extract(_ context.Context, req Request) (json.RawMessage, error) {
	f.Last = req
	if f.Err != nil {
		return nil, f.Err
	}
	return jsonAnswer(f.Answer)
}
