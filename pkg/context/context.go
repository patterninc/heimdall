package context

import (
	"encoding/json"
	"fmt"
	"strings"
)

const redactedValue = `REDACTED`

// sensitiveKeys are context field names whose values must never leave the
// process via JSON APIs or YAML output (heimdall print). Matching is
// case-insensitive. Values are retained in-memory and when persisting via String().
var sensitiveKeys = map[string]struct{}{
	`password`:    {},
	`private_key`: {},
	`token`:       {},
}

type Context map[string]any

func New(v any) *Context {

	// Avoid Context.MarshalJSON so secrets are not redacted when cloning.
	data, err := marshalRaw(v)
	if err != nil {
		panic(`cannot marshal json`)
	}

	value := make(map[string]any)

	if err := json.Unmarshal(data, &value); err != nil {
		panic(`cannot unmarshal json`)
	}

	return (*Context)(&value)

}

func marshalRaw(v any) ([]byte, error) {
	switch t := v.(type) {
	case Context:
		return json.Marshal(map[string]any(t))
	case *Context:
		if t == nil {
			return []byte(`null`), nil
		}
		return json.Marshal(map[string]any(*t))
	default:
		return json.Marshal(v)
	}
}

// AddSensitiveKeys registers additional context keys that should be redacted
// from JSON responses. Keys are matched case-insensitively.
func AddSensitiveKeys(keys []string) {
	for _, key := range keys {
		key = strings.ToLower(strings.TrimSpace(key))
		if key != `` {
			sensitiveKeys[key] = struct{}{}
		}
	}
}

// UnmarshalYAML turns every key into a string, at any depth. YAML allows keys that aren't strings
// (true, 1.5, 8080) and decodes their mappings as map[any]any, which JSON can't encode: the context
// couldn't be saved, handed to its plugin or returned by the API.
func (c *Context) UnmarshalYAML(unmarshal func(any) error) error {

	value := make(map[string]any)

	if err := unmarshal(&value); err != nil {
		return err
	}

	for k, v := range value {
		v, err := stringKeys(v)
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		value[k] = v
	}

	*c = value

	return nil

}

// stringKeys returns v with every map[any]any inside it, at any depth, made a map[string]any. Two
// keys that become the same string (1 and "1") are an error: one value would silently be lost.
func stringKeys(v any) (any, error) {
	switch t := v.(type) {
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			key := fmt.Sprint(k)
			if _, dup := out[key]; dup {
				return nil, fmt.Errorf("key %q appears twice once keys are strings", key)
			}
			item, err := stringKeys(item)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			out[key] = item
		}
		return out, nil
	case map[string]any:
		for k, item := range t {
			item, err := stringKeys(item)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			t[k] = item
		}
		return t, nil
	case []any:
		for i, item := range t {
			item, err := stringKeys(item)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			t[i] = item
		}
		return t, nil
	default:
		return v, nil
	}
}

func (c *Context) UnmarshalJSON(data []byte) error {

	value := make(map[string]any)

	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}

	*c = value

	return nil

}

// MarshalJSON redacts sensitive fields for API responses. Internal helpers
// (String, Unmarshal) marshal the underlying map so plugins and DB storage
// still see real secrets.
func (c Context) MarshalJSON() ([]byte, error) {
	if c == nil {
		return []byte(`null`), nil
	}
	return json.Marshal(redactMap(c))
}

// MarshalYAML redacts sensitive fields the same way, for `heimdall print`. Nothing persists a
// Context as YAML; if that ever changes, marshal the underlying map instead, as String does.
func (c Context) MarshalYAML() (any, error) {
	if c == nil {
		return nil, nil
	}
	return redactMap(c), nil
}

func (c *Context) Unmarshal(v any) error {

	// Marshal the underlying map so sensitive values are not redacted.
	data, err := json.Marshal(map[string]any(*c))

	if err != nil {
		return err
	}

	return json.Unmarshal(data, v)

}

func (c *Context) String() string {

	if c == nil {
		return ``
	}

	// Persist the real context; do not go through MarshalJSON redaction.
	data, _ := json.Marshal(map[string]any(*c))

	return string(data)

}

func isSensitiveKey(key string) bool {
	_, ok := sensitiveKeys[strings.ToLower(key)]
	return ok
}

func redactMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if isSensitiveKey(k) {
			out[k] = redactedValue
			continue
		}
		out[k] = redactValue(v)
	}
	return out
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return redactMap(t)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = redactValue(item)
		}
		return out
	default:
		return v
	}
}
