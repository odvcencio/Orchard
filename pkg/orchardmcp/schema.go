package orchardmcp

import "sort"

// Property describes a single JSON Schema property.
type Property struct {
	Type        string              `json:"type"`
	Description string              `json:"description,omitempty"`
	Enum        []string            `json:"enum,omitempty"`
	Items       *Property           `json:"items,omitempty"`
	Properties  map[string]Property `json:"properties,omitempty"`
}

// Schema is a convenience builder for JSON Schema objects.
type Schema struct {
	Properties map[string]Property
	Required   []string
}

// ToMap serializes the schema to a map suitable for MCP tool inputSchema.
func (s Schema) ToMap() map[string]any {
	props := make(map[string]any, len(s.Properties))
	for k, v := range s.Properties {
		props[k] = propertyToMap(v)
	}
	req := make([]string, len(s.Required))
	copy(req, s.Required)
	sort.Strings(req)
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             req,
		"additionalProperties": false,
	}
}

func propertyToMap(p Property) map[string]any {
	m := map[string]any{"type": p.Type}
	if p.Description != "" {
		m["description"] = p.Description
	}
	if len(p.Enum) > 0 {
		m["enum"] = p.Enum
	}
	if p.Items != nil {
		m["items"] = propertyToMap(*p.Items)
	}
	if len(p.Properties) > 0 {
		sub := make(map[string]any, len(p.Properties))
		for k, v := range p.Properties {
			sub[k] = propertyToMap(v)
		}
		m["properties"] = sub
	}
	return m
}
