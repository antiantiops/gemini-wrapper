package openai

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
)

// validateArgumentSchema checks decoded JSON values against the supported JSON Schema subset.
func validateArgumentSchema(value any, schema any) error {
	if schema == nil {
		return nil
	}
	s, ok := schema.(map[string]any)
	if !ok {
		return errors.New("invalid argument schema")
	}
	if enum, exists := s["enum"]; exists {
		choices, ok := enum.([]any)
		if !ok {
			return errors.New("invalid argument schema")
		}
		found := false
		for _, choice := range choices {
			if reflect.DeepEqual(value, choice) {
				found = true
				break
			}
		}
		if !found {
			return errors.New("argument does not match schema")
		}
	}
	for keyword, mode := range map[string]string{"anyOf": "any", "oneOf": "one", "allOf": "all"} {
		if raw, exists := s[keyword]; exists {
			branches, ok := raw.([]any)
			if !ok {
				return errors.New("invalid argument schema")
			}
			matches := 0
			for _, branch := range branches {
				if validateArgumentSchema(value, branch) == nil {
					matches++
				} else if mode == "all" {
					return errors.New("argument does not match schema")
				}
			}
			if (mode == "any" && matches < 1) || (mode == "one" && matches != 1) {
				return errors.New("argument does not match schema")
			}
		}
	}
	if rawType, exists := s["type"]; exists {
		types, ok := rawType.([]any)
		if !ok {
			types = []any{rawType}
		}
		matched := false
		for _, typ := range types {
			name, ok := typ.(string)
			if !ok {
				return errors.New("invalid argument schema")
			}
			if jsonTypeMatches(value, name) {
				matched = true
				break
			}
		}
		if !matched {
			return errors.New("argument does not match schema")
		}
	}
	if object, ok := value.(map[string]any); ok {
		if raw, exists := s["required"]; exists {
			required, ok := raw.([]any)
			if !ok {
				return errors.New("invalid argument schema")
			}
			for _, item := range required {
				key, ok := item.(string)
				if !ok {
					return errors.New("invalid argument schema")
				}
				if _, exists := object[key]; !exists {
					return errors.New("argument does not match schema")
				}
			}
		}
		properties, hasProperties := s["properties"]
		propertyMap, ok := properties.(map[string]any)
		if hasProperties && !ok {
			return errors.New("invalid argument schema")
		}
		for key, item := range object {
			propertySchema, declared := propertyMap[key]
			if declared {
				if err := validateArgumentSchema(item, propertySchema); err != nil {
					return err
				}
			} else if s["additionalProperties"] == false {
				return errors.New("argument does not match schema")
			}
		}
	}
	if array, ok := value.([]any); ok {
		if itemSchema, exists := s["items"]; exists {
			for _, item := range array {
				if err := validateArgumentSchema(item, itemSchema); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func jsonTypeMatches(value any, typ string) bool {
	switch typ {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "number":
		_, ok := jsonNumber(value)
		return ok
	case "integer":
		n, ok := jsonNumber(value)
		return ok && math.Trunc(n) == n
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	default:
		return false
	}
}

func jsonNumber(value any) (float64, bool) {
	switch n := value.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	}
	return 0, false
}
