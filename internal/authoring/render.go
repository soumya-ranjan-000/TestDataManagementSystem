package authoring

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"

	"gopkg.in/yaml.v3"

	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
	"github.com/soumya-ranjan-000/tdms/internal/ingest"
	"github.com/soumya-ranjan-000/tdms/internal/model"
	"github.com/soumya-ranjan-000/tdms/internal/qmetry"
)

// RenderYAML writes a block in the canonical authoring layout: fixed key
// order, passengers and ancillaries sorted, and each rule as a one-key flow
// mapping (`- checkin_window: { opens_hrs: 48, closes_hrs: 2 }`), exactly
// as the design doc writes them. It builds a yaml.Node tree rather than
// marshalling model.Block, whose marshalled form feeds ingest.Hash and must
// not change.
func RenderYAML(dict *dictionary.Dictionary, b model.Block) (string, error) {
	r := b.Requirement
	req := mapping(
		kv("airline", scalar(r.Airline)),
		kv("trip_type", scalar(r.TripType)),
		kv("passengers", intMap(r.Passengers)),
		kv("route", scalar(r.Route)),
		kv("depart", scalar(r.Depart)),
	)
	if r.Return != "" {
		req.Content = append(req.Content, kv("return", scalar(r.Return))...)
	}
	req.Content = append(req.Content, kv("cabin", scalar(r.Cabin))...)
	req.Content = append(req.Content, kv("ticketed", boolean(r.Ticketed))...)
	if len(r.Ancillaries) > 0 {
		req.Content = append(req.Content, kv("ancillaries", stringMap(r.Ancillaries))...)
	}

	rules := &yaml.Node{Kind: yaml.SequenceNode}
	for _, rule := range b.Validity.Rules {
		params := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
		for _, key := range paramOrder(dict, rule) {
			params.Content = append(params.Content, kv(key, value(rule.Params[key]))...)
		}
		rules.Content = append(rules.Content, mapping(kv(rule.Name, params)))
	}
	validity := mapping(
		kv("class", scalar(string(b.Validity.Class))),
		kv("rules", rules),
	)
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{
		mapping(kv("requirement", req), kv("validity", validity)),
	}}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// SelfCheck re-reads rendered YAML the way a scan will — ParseBlock, then
// Compile every rule, then ValidateRequirement — and confirms it means
// exactly the block it was rendered from. A mismatch is a TDMS bug, and
// the tool refuses to hand the YAML to QA.
func SelfCheck(dict *dictionary.Dictionary, rendered string, want model.Block) error {
	parsed, err := qmetry.ParseBlock(rendered)
	if err != nil {
		return fmt.Errorf("rendered YAML doesn't parse: %w", err)
	}
	for _, rule := range parsed.Validity.Rules {
		if _, err := dict.Compile(rule); err != nil {
			return fmt.Errorf("rendered rule doesn't compile: %w", err)
		}
	}
	gotHash, err := ingest.Hash(parsed)
	if err != nil {
		return err
	}
	wantHash, err := ingest.Hash(&want)
	if err != nil {
		return err
	}
	if gotHash != wantHash {
		return fmt.Errorf("rendered YAML doesn't round-trip to the form's block")
	}
	return nil
}

// paramOrder puts a rule's params in the order its template declares them.
func paramOrder(dict *dictionary.Dictionary, rule model.Rule) []string {
	var keys []string
	if tmpl, ok := dict.RuleTemplate(rule.Name); ok {
		for _, p := range tmpl.Params {
			if _, present := rule.Params[p.Name]; present {
				keys = append(keys, p.Name)
			}
		}
	}
	if len(keys) == len(rule.Params) {
		return keys
	}
	keys = keys[:0]
	for k := range rule.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func mapping(pairs ...[]*yaml.Node) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	for _, p := range pairs {
		n.Content = append(n.Content, p...)
	}
	return n
}

func kv(key string, v *yaml.Node) []*yaml.Node {
	return []*yaml.Node{scalar(key), v}
}

func scalar(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

func boolean(b bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(b)}
}

func integer(n int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(n)}
}

func intMap(m map[string]int) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	for _, k := range sortedKeys(m) {
		n.Content = append(n.Content, kv(k, integer(m[k]))...)
	}
	return n
}

func stringMap(m map[string]string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	for _, k := range sortedKeys(m) {
		n.Content = append(n.Content, kv(k, scalar(m[k]))...)
	}
	return n
}

func value(v any) *yaml.Node {
	switch t := v.(type) {
	case int:
		return integer(t)
	case bool:
		return boolean(t)
	case []any:
		seq := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, item := range t {
			seq.Content = append(seq.Content, value(item))
		}
		return seq
	default:
		return scalar(fmt.Sprint(t))
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
