// SPDX-License-Identifier: Apache-2.0

package diff

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

type requestSchemaPair struct {
	base, rev *openapi3.Schema
}

type requestPropertyComparison struct {
	visiting map[requestSchemaPair]bool
	schema   string // empty when the artifact is experimental
	findings []Change
}

// withUnwrappedRequestProperties exposes newly referenced property constraints
// to oasdiff on a copy of the synthetic POST operations. The components and
// synthetic GET responses retain their original schemas.
func withUnwrappedRequestProperties(base, rev *openapi3.T) (*openapi3.T, []Change) {
	if base.Components == nil || rev.Components == nil {
		return rev, nil
	}

	var paths map[string]*openapi3.PathItem
	var findings []Change
	for name, revSchema := range rev.Components.Schemas {
		baseSchema := base.Components.Schemas[name]
		comparison := requestPropertyComparison{visiting: make(map[requestSchemaPair]bool)}
		if schemaStatus(baseSchema) != "experimental" && schemaStatus(revSchema) != "experimental" {
			comparison.schema = name
		}
		compared := comparison.unwrapProperties(baseSchema, revSchema, "")
		findings = append(findings, comparison.findings...)
		if compared == revSchema {
			continue
		}

		if paths == nil {
			paths = rev.Paths.Map()
		}
		path := "/_schema/" + name
		pathItem := *paths[path]
		post := *pathItem.Post
		body := *post.RequestBody.Value
		body.Content = openapi3.NewContentWithJSONSchemaRef(compared)
		post.RequestBody = &openapi3.RequestBodyRef{Value: &body}
		pathItem.Post = &post
		paths[path] = &pathItem
	}
	if paths == nil {
		return rev, nil
	}

	compared := *rev
	compared.Paths = openapi3.NewPathsWithCapacity(len(paths))
	compared.Paths.Origin = rev.Paths.Origin
	compared.Paths.Extensions = rev.Paths.Extensions
	for path, item := range paths {
		compared.Paths.Set(path, item)
	}
	slices.SortFunc(findings, func(a, b Change) int {
		if bySchema := cmp.Compare(a.Schema, b.Schema); bySchema != 0 {
			return bySchema
		}
		return cmp.Compare(a.Text, b.Text)
	})
	return &compared, findings
}

func (comparison *requestPropertyComparison) unwrapProperties(base, rev *openapi3.SchemaRef, parent string) *openapi3.SchemaRef {
	if base == nil || base.Value == nil || rev == nil || rev.Value == nil {
		return rev
	}
	pair := requestSchemaPair{base: base.Value, rev: rev.Value}
	if comparison.visiting[pair] {
		return rev
	}
	comparison.visiting[pair] = true
	defer delete(comparison.visiting, pair)

	var properties openapi3.Schemas
	for name, property := range rev.Value.Properties {
		oldProperty := base.Value.Properties[name]
		path := requestPropertyPath(parent, name)
		compared := unwrapNewPropertyReference(oldProperty, property)
		if compared == property {
			compared = comparison.unwrapProperties(oldProperty, property, path)
		} else if comparison.schema != "" {
			comparison.checkReferencedConstraint(path, oldProperty.Value, property.Value, compared.Value)
		}
		if compared == property {
			continue
		}
		if properties == nil {
			properties = maps.Clone(rev.Value.Properties)
		}
		properties[name] = compared
	}
	items := comparison.unwrapProperties(base.Value.Items, rev.Value.Items, requestPropertyPath(parent, "items"))
	if properties == nil && items == rev.Value.Items {
		return rev
	}

	schema := *rev.Value
	if properties != nil {
		schema.Properties = properties
	}
	schema.Items = items
	compared := *rev
	compared.Value = &schema
	return &compared
}

func (comparison *requestPropertyComparison) checkReferencedConstraint(path string, before, wrapper, resolved *openapi3.Schema) {
	witness := referencedStringWitness(before, wrapper, resolved)
	if witness == "" {
		return
	}
	comparison.findings = append(comparison.findings, Change{
		ID:     requestPropertyReferencedConstraintTightenedID,
		Schema: comparison.schema,
		Text: fmt.Sprintf("the request property %q uses %s and rejects %q, which the baseline accepted",
			path, wrapper.AllOf[0].Ref, witness),
	})
}

func requestPropertyPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

// unwrapNewPropertyReference only handles the transition from an inline field
// to the shape Gemara emits for a described reference. Validation keywords on
// the wrapper itself and existing allOf compositions stay intact.
func unwrapNewPropertyReference(base, rev *openapi3.SchemaRef) *openapi3.SchemaRef {
	if base == nil || base.Value == nil || base.Ref != "" || len(base.Value.AllOf) != 0 ||
		rev == nil || rev.Value == nil || rev.Ref != "" || len(rev.Value.AllOf) != 1 {
		return rev
	}

	wrapper := rev.Value
	member := wrapper.AllOf[0]
	if member == nil || member.Value == nil {
		return rev
	}
	name, local := strings.CutPrefix(member.Ref, "#/components/schemas/")
	if !local || name == "" || strings.Contains(name, "/") {
		return rev
	}

	// Allow only descriptive metadata alongside allOf so unwrapping cannot
	// discard a second constraint, including newer OpenAPI keywords.
	siblings := withoutSchemaAnnotations(wrapper)
	siblings.AllOf = nil
	if !reflect.DeepEqual(siblings, openapi3.Schema{}) {
		return rev
	}

	schema := *member.Value
	if wrapper.Description != "" {
		schema.Description = wrapper.Description
	}
	if wrapper.Title != "" {
		schema.Title = wrapper.Title
	}
	if wrapper.Origin != nil {
		schema.Origin = wrapper.Origin
	}
	compared := *rev
	compared.Value = &schema
	return &compared
}

func withoutSchemaAnnotations(schema *openapi3.Schema) openapi3.Schema {
	validation := *schema
	validation.Origin = nil
	validation.Description = ""
	validation.Title = ""
	return validation
}
