package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/dungle-scrubs/svcs-macos"
	"github.com/dungle-scrubs/svcs-macos/internal/paths"
)

const (
	defaultLabelPrefix   = "com.svcs."
	defaultHealthTimeout = 5.0
	opSecretRefPrefix    = "op://"
	schemaResourceID     = "svcs.schema.json"
)

// Parse decodes YAML, validates against the embedded schema, applies defaults
// and ~ expansion, and returns a fully-resolved Config plus non-fatal Warnings.
func Parse(data []byte) (*Config, []Warning, error) {
	// Require one document so a trailing service cannot disappear during prune.
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var raw any
	if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("parse YAML: %w", err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return nil, nil, errors.New("found a second document. Use one YAML document per fragment")
	} else if !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("extra YAML content after the first document: %w", err)
	}
	jsonish, err := yamlToJSONish(raw)
	if err != nil {
		return nil, nil, err
	}

	// 2. Validate against the embedded JSON Schema.
	if err := validateAgainstSchema(jsonish); err != nil {
		return nil, nil, err
	}

	// 3. Decode into a typed staging struct so optional booleans round-trip.
	var staging stagedConfig
	if err := yaml.Unmarshal(data, &staging); err != nil {
		return nil, nil, fmt.Errorf("decode typed config: %w", err)
	}

	// 4. Resolve defaults, expand ~, derive secret bookkeeping, gather warnings.
	return resolve(&staging)
}

type stagedConfig struct {
	Version  int                       `yaml:"version"`
	Services map[string]*stagedService `yaml:"services"`
}

type stagedService struct {
	Label            string            `yaml:"label"`
	Command          string            `yaml:"command"`
	Args             []string          `yaml:"args"`
	WorkingDirectory string            `yaml:"workingDirectory"`
	RunAtLoad        *bool             `yaml:"runAtLoad"`
	KeepAlive        *stagedKeepAlive  `yaml:"keepAlive"`
	ThrottleInterval *int              `yaml:"throttleInterval"`
	ProcessType      string            `yaml:"processType"`
	Schedule         *stagedSchedule   `yaml:"schedule"`
	Environment      map[string]string `yaml:"environment"`
	OpchainIdentity  string            `yaml:"opchainIdentity"`
	Logs             *stagedLogs       `yaml:"logs"`
	Health           *stagedHealth     `yaml:"health"`
}

// stagedKeepAlive captures launchd's polymorphic keepAlive: bool OR dict.
// Exactly one of AsBool / AsConditions is set after UnmarshalYAML.
type stagedKeepAlive struct {
	AsBool       *bool
	AsConditions *KeepAliveConditions
}

func (s *stagedKeepAlive) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		var b bool
		if err := node.Decode(&b); err != nil {
			return fmt.Errorf("keepAlive scalar must be bool: %w", err)
		}
		s.AsBool = &b
	case yaml.MappingNode:
		var raw stagedKeepAliveDict
		if err := node.Decode(&raw); err != nil {
			return fmt.Errorf("keepAlive map: %w", err)
		}
		s.AsConditions = raw.toConditions()
	default:
		return fmt.Errorf("keepAlive must be a bool or a map, got YAML kind %d", node.Kind)
	}
	return nil
}

type stagedKeepAliveDict struct {
	SuccessfulExit     *bool `yaml:"successfulExit"`
	Crashed            *bool `yaml:"crashed"`
	NetworkState       *bool `yaml:"networkState"`
	AfterInitialDemand *bool `yaml:"afterInitialDemand"`
}

func (d stagedKeepAliveDict) toConditions() *KeepAliveConditions {
	return &KeepAliveConditions{
		SuccessfulExit:     d.SuccessfulExit,
		Crashed:            d.Crashed,
		NetworkState:       d.NetworkState,
		AfterInitialDemand: d.AfterInitialDemand,
	}
}

type stagedSchedule struct {
	Minute  *int `yaml:"minute"`
	Hour    *int `yaml:"hour"`
	Day     *int `yaml:"day"`
	Weekday *int `yaml:"weekday"`
	Month   *int `yaml:"month"`
}

func (s stagedSchedule) toSchedule() *Schedule {
	return &Schedule{
		Minute:  s.Minute,
		Hour:    s.Hour,
		Day:     s.Day,
		Weekday: s.Weekday,
		Month:   s.Month,
	}
}

type stagedLogs struct {
	Stdout string `yaml:"stdout"`
	Stderr string `yaml:"stderr"`
}

type stagedHealth struct {
	Command        string   `yaml:"command"`
	TimeoutSeconds *float64 `yaml:"timeoutSeconds"`
}

func resolve(s *stagedConfig) (*Config, []Warning, error) {
	cfg := &Config{
		Version:  s.Version,
		Services: make(map[string]*Service, len(s.Services)),
	}
	var warns []Warning

	// Stable iteration so warnings come out in a deterministic order.
	names := make([]string, 0, len(s.Services))
	for n := range s.Services {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, name := range names {
		raw := s.Services[name]
		svc, w, err := resolveService(name, raw)
		if err != nil {
			return nil, nil, err
		}
		cfg.Services[name] = svc
		warns = append(warns, w...)
	}
	return cfg, warns, nil
}

func resolveService(name string, raw *stagedService) (*Service, []Warning, error) {
	svc := &Service{
		Name:        name,
		Args:        raw.Args,
		Environment: raw.Environment,
		SecretRefs:  map[string]string{},
		PlainEnv:    map[string]string{},
	}

	// Label: default if unset; warn if user-supplied label lacks the recommended prefix.
	var warns []Warning
	if raw.Label == "" {
		svc.Label = defaultLabelPrefix + name
	} else {
		svc.Label = raw.Label
		if !strings.HasPrefix(raw.Label, defaultLabelPrefix) {
			warns = append(warns, Warning{
				Code:    "label-prefix",
				Service: name,
				Message: fmt.Sprintf(
					"label %q does not start with %q; services with this prefix group together "+
						"under System Settings → Login Items → Allow in the Background",
					raw.Label, defaultLabelPrefix),
			})
		}
	}

	// Booleans: nil -> default per RFC.
	svc.RunAtLoad = true
	if raw.RunAtLoad != nil {
		svc.RunAtLoad = *raw.RunAtLoad
	}
	svc.KeepAlive = false
	if raw.KeepAlive != nil {
		switch {
		case raw.KeepAlive.AsBool != nil:
			svc.KeepAlive = *raw.KeepAlive.AsBool
		case raw.KeepAlive.AsConditions != nil:
			svc.KeepAliveConditions = raw.KeepAlive.AsConditions
		}
	}

	// ThrottleInterval / ProcessType / Schedule: pass-through; schema enforces shape.
	svc.ThrottleInterval = raw.ThrottleInterval
	svc.ProcessType = raw.ProcessType
	if raw.Schedule != nil {
		svc.Schedule = raw.Schedule.toSchedule()
	}

	// Path expansion.
	cmd, err := paths.Expand(raw.Command)
	if err != nil {
		return nil, nil, fmt.Errorf("services.%s.command: %w", name, err)
	}
	if !filepath.IsAbs(cmd) {
		return nil, nil, fmt.Errorf("services.%s.command: %q is not an absolute path after ~ expansion", name, raw.Command)
	}
	svc.Command = cmd

	if raw.WorkingDirectory != "" {
		wd, err := paths.Expand(raw.WorkingDirectory)
		if err != nil {
			return nil, nil, fmt.Errorf("services.%s.workingDirectory: %w", name, err)
		}
		svc.WorkingDirectory = wd
	}

	if raw.Logs != nil {
		logs := &Logs{}
		if raw.Logs.Stdout != "" {
			out, err := paths.Expand(raw.Logs.Stdout)
			if err != nil {
				return nil, nil, fmt.Errorf("services.%s.logs.stdout: %w", name, err)
			}
			logs.Stdout = out
		}
		if raw.Logs.Stderr != "" {
			errp, err := paths.Expand(raw.Logs.Stderr)
			if err != nil {
				return nil, nil, fmt.Errorf("services.%s.logs.stderr: %w", name, err)
			}
			logs.Stderr = errp
		}
		svc.Logs = logs
	}

	if raw.Health != nil {
		h := &Health{
			Command:        raw.Health.Command,
			TimeoutSeconds: defaultHealthTimeout,
		}
		if raw.Health.TimeoutSeconds != nil {
			h.TimeoutSeconds = *raw.Health.TimeoutSeconds
		}
		svc.Health = h
	}

	// op:// detection. PlainEnv / SecretRefs partition Environment.
	for k, v := range raw.Environment {
		if strings.HasPrefix(v, opSecretRefPrefix) {
			svc.SecretRefs[k] = v
			svc.HasSecrets = true
		} else {
			svc.PlainEnv[k] = v
		}
	}

	svc.OpchainIdentity = raw.OpchainIdentity
	if svc.OpchainIdentity != "" && !svc.HasSecrets {
		warns = append(warns, Warning{
			Code:    "opchain-identity-unused",
			Service: name,
			Message: fmt.Sprintf("opchainIdentity %q has no effect: no environment value is an op:// reference", svc.OpchainIdentity),
		})
	}

	return svc, warns, nil
}

// validateAgainstSchema runs the parsed YAML through the embedded
// svcs.schema.json and returns a multi-error citing field paths.
func validateAgainstSchema(doc any) error {
	var schemaDoc any
	if err := json.Unmarshal(svcs.SchemaJSON, &schemaDoc); err != nil {
		return fmt.Errorf("internal: decode embedded schema: %w", err)
	}

	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	if err := c.AddResource(schemaResourceID, schemaDoc); err != nil {
		return fmt.Errorf("internal: register schema: %w", err)
	}
	sch, err := c.Compile(schemaResourceID)
	if err != nil {
		return fmt.Errorf("internal: compile schema: %w", err)
	}

	if err := sch.Validate(doc); err != nil {
		var verr *jsonschema.ValidationError
		if errors.As(err, &verr) {
			return formatValidationError(verr)
		}
		return err
	}
	return nil
}

// formatValidationError flattens a jsonschema validation error tree into a
// joined error citing each field path that failed.
func formatValidationError(v *jsonschema.ValidationError) error {
	var leaves []string
	collectLeaves(v, &leaves)
	if len(leaves) == 0 {
		return errors.New("config validation failed (no detail)")
	}
	sort.Strings(leaves)
	var b bytes.Buffer
	b.WriteString("config validation failed:\n")
	for _, line := range leaves {
		b.WriteString("  - ")
		b.WriteString(line)
		b.WriteString("\n")
	}
	return errors.New(strings.TrimRight(b.String(), "\n"))
}

func collectLeaves(v *jsonschema.ValidationError, out *[]string) {
	if v == nil {
		return
	}
	if len(v.Causes) == 0 {
		path := pathString(v.InstanceLocation)
		*out = append(*out, fmt.Sprintf("%s: %s", path, v.ErrorKind))
		return
	}
	for _, c := range v.Causes {
		collectLeaves(c, out)
	}
}

func pathString(loc []string) string {
	if len(loc) == 0 {
		return "(root)"
	}
	return strings.Join(loc, ".")
}

// yamlToJSONish converts the result of yaml.Unmarshal into the shape
// santhosh-tekuri/jsonschema expects (map[string]any with no
// map[interface{}]interface{} sub-trees). yaml.v3 already decodes into
// map[string]any but we round-trip through JSON to be safe.
func yamlToJSONish(in any) (any, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("normalize YAML to JSON shape: %w", err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("normalize YAML to JSON shape: %w", err)
	}
	return out, nil
}
