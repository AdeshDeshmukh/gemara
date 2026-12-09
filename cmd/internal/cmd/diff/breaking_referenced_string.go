// SPDX-License-Identifier: Apache-2.0

package diff

import (
	"context"
	"reflect"
	"regexp"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

const requestPropertyReferencedConstraintTightenedID = "request-property-referenced-constraint-tightened"

// Match only an anchored alternation of up to eight short literal prefixes.
// Interpret these as sample inputs, not as a general regex-language comparison.
var guardedStringPrefixes = regexp.MustCompile(`^\^\(\?:([a-zA-Z0-9_-]{1,32}(?:\|[a-zA-Z0-9_-]{1,32}){0,7})\):$`)

// referencedStringWitness covers the projected Digest shape, where oasdiff
// misses the transition from a flat pattern to two guarded oneOf branches.
// A result requires an old-valid, new-invalid value on the actual field schemas.
func referencedStringWitness(base, wrapper, resolved *openapi3.Schema) string {
	if !base.Type.Is(openapi3.TypeString) || !resolved.Type.Is(openapi3.TypeString) ||
		base.Pattern == "" || len(resolved.OneOf) != 2 {
		return ""
	}

	// Leave ordinary scalar constraints to oasdiff. This fallback compares a
	// baseline pattern to the guarded composition alone.
	old := withoutSchemaAnnotations(base)
	old.Type, old.Pattern = nil, ""
	next := withoutSchemaAnnotations(resolved)
	next.Type, next.OneOf = nil, nil
	for _, schema := range []*openapi3.Schema{&old, &next} {
		if _, ok := schema.Extensions["x-status"]; ok && len(schema.Extensions) == 1 {
			schema.Extensions = nil
		}
		if !reflect.DeepEqual(*schema, openapi3.Schema{}) {
			return ""
		}
	}

	prefixes := guardedPrefixes(base.Pattern, resolved.OneOf)
	if len(prefixes) == 0 || base.Validate(context.Background()) != nil || wrapper.Validate(context.Background()) != nil {
		return ""
	}
	for _, prefix := range prefixes {
		sample := prefix + ":0"
		if base.VisitJSON(sample) == nil && wrapper.VisitJSON(sample) != nil {
			return sample
		}
	}
	return ""
}

func guardedPrefixes(baselinePattern string, branches openapi3.SchemaRefs) []string {
	var positive, negative string
	for _, branch := range branches {
		if branch == nil || branch.Ref != "" || branch.Value == nil || len(branch.Value.AllOf) != 2 {
			return nil
		}

		branchShape := withoutSchemaAnnotations(branch.Value)
		branchShape.AllOf = nil
		if !reflect.DeepEqual(branchShape, openapi3.Schema{}) {
			return nil
		}

		guard, shared := branch.Value.AllOf[0], branch.Value.AllOf[1]
		if plainStringPattern(guard) == baselinePattern {
			guard, shared = shared, guard
		}
		if plainStringPattern(shared) != baselinePattern || guard == nil || guard.Ref != "" || guard.Value == nil {
			return nil
		}

		if pattern := plainStringPattern(guard); pattern != "" {
			positive = pattern
			continue
		}
		negative = plainStringPattern(guard.Value.Not)
		guardShape := withoutSchemaAnnotations(guard.Value)
		guardShape.Not = nil
		if negative == "" || !reflect.DeepEqual(guardShape, openapi3.Schema{}) {
			return nil
		}
	}

	match := guardedStringPrefixes.FindStringSubmatch(negative)
	if len(match) == 0 || positive == "" {
		return nil
	}
	for _, pattern := range []string{baselinePattern, positive} {
		if _, err := regexp.Compile(pattern); err != nil {
			return nil
		}
	}
	return strings.Split(match[1], "|")
}

// plainStringPattern ignores a redundant string type inside an already typed
// composition. Additional keywords make the branch ineligible for probing.
func plainStringPattern(ref *openapi3.SchemaRef) string {
	if ref == nil || ref.Ref != "" || ref.Value == nil {
		return ""
	}
	shape := withoutSchemaAnnotations(ref.Value)
	if shape.Type.Is(openapi3.TypeString) {
		shape.Type = nil
	}
	shape.Pattern = ""
	if !reflect.DeepEqual(shape, openapi3.Schema{}) {
		return ""
	}
	return ref.Value.Pattern
}
