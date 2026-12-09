package builtin

import (
	"fmt"
	"sort"
	"strings"
)

// ── spawn-parameter contract ──
//
// Each type declares the keys it reads in its own file, next to its builder;
// Registry.RegisterType turns that list into the check. TestSpawnParamsCoverEveryBuilder
// fails when a builder type has no contract, or a contract has no builder.

// ParamSpec is one spawn parameter a type accepts. Secret marks a param that
// carries a credential: the control plane seals a literal value into the vault
// and stores only a `vault:` reference, so the token never lands in
// workers.json.
//
// The contract is a single declaration — accepted keys and their secrecy — so a
// new credential param cannot be added without its secrecy being decided in the
// same edit.
type ParamSpec struct {
	Name   string
	Secret bool
	// Type is the JSON type the value should have ("string", "number", "boolean",
	// "array", "object"); "" means undocumented. Documentation only.
	Type string
	// Required fails the call when the key is absent from params.
	Required bool
	// Default is the documented default (prose), not applied here.
	Default string
	// Group is a display category (e.g. "identity", "model", "budget",
	// "collaboration") for grouping the parameter list in help / schema.
	Group string
}

// Names returns the accepted parameter names of a contract, in declaration order.
func Names(specs []ParamSpec) []string {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.Name)
	}
	return out
}

// SecretNames returns the names of the credential-bearing params, in declaration
// order. It is empty when the type has none.
func SecretNames(specs []ParamSpec) []string {
	var out []string
	for _, s := range specs {
		if s.Secret {
			out = append(out, s.Name)
		}
	}
	return out
}

func ValidateProcessParams(params map[string]any) error {
	for k, v := range params {
		if k == "" || strings.ContainsAny(k, "=\x00") {
			return fmt.Errorf("params key %q is not a valid environment variable name", k)
		}
		if strings.HasPrefix(k, "NIQ_") {
			return fmt.Errorf("params key %q is reserved by the host", k)
		}
		if _, ok := v.(string); !ok {
			return fmt.Errorf("params value for %q must be a string (managed-process params become env)", k)
		}
	}
	return nil
}

// CheckSpawnParams returns the validator for one type: it reports every
// parameter the type does not read, and lists what it does; it also fails when
// a required parameter is absent.
func CheckSpawnParams(typ string, specs []ParamSpec) func(params map[string]any) error {
	recognized := Names(specs)
	acceptedList := make([]string, 0, len(recognized))
	valid := make(map[string]bool, len(recognized))
	var required []string
	for _, s := range specs {
		acceptedList = append(acceptedList, s.Name)
		valid[s.Name] = true
		if s.Required {
			required = append(required, s.Name)
		}
	}
	sort.Strings(acceptedList)
	sort.Strings(required)
	acceptedJoined := strings.Join(acceptedList, ", ")

	return func(params map[string]any) error {
		var unknown []string
		for k := range params {
			if !valid[k] {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			described := make([]string, 0, len(unknown))
			for _, k := range unknown {
				described = append(described, fmt.Sprintf("%q", k))
			}
			noun := "parameter"
			if len(unknown) > 1 {
				noun = "parameters"
			}
			return fmt.Errorf("unknown spawn %s %s; %s accepts: %s",
				noun, strings.Join(described, ", "), typ, acceptedJoined)
		}
		var missing []string
		for _, name := range required {
			if _, ok := params[name]; !ok {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			noun := "parameter"
			if len(missing) > 1 {
				noun = "parameters"
			}
			return fmt.Errorf("%s requires spawn %s: %s", typ, noun, strings.Join(missing, ", "))
		}
		return nil
	}
}
