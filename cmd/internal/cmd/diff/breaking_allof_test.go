// SPDX-License-Identifier: Apache-2.0

package diff

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oasdiff/oasdiff/checker"
)

func TestBreakingChangesSingleReferenceAllOf(t *testing.T) {
	t.Run("digest_tightening", func(t *testing.T) {
		digest := allOfDigestTarget("^(?:sha256:[a-f0-9]{64}|sha512:[a-f0-9]{128}|blake3:[a-f0-9]{64})$")
		before := allOfPattern(digestFixtureGrammar)
		wrapper := allOfReferenceWrapper("Digest")
		basePath := writeAllOfSpec(t, openapi3.Schemas{
			"EvidenceMapping": allOfStableObject("digest", before),
		})
		revPath := writeAllOfSpec(t, openapi3.Schemas{
			"EvidenceMapping": allOfStableObject("digest", wrapper),
			"Digest":          digest.NewRef(),
		})
		base := loadAllOfSpec(t, basePath)
		rev := loadAllOfSpec(t, revPath)
		oldProperty := base.Components.Schemas["EvidenceMapping"].Value.Properties["digest"].Value
		newProperty := rev.Components.Schemas["EvidenceMapping"].Value.Properties["digest"].Value
		if len(newProperty.AllOf) != 1 || newProperty.AllOf[0].Ref != "#/components/schemas/Digest" {
			t.Fatalf("expected the projected Digest reference, got %+v", newProperty.AllOf)
		}
		compared, _ := withUnwrappedRequestProperties(base, rev)
		comparedDigest := compared.Paths.Value("/_schema/EvidenceMapping").Post.RequestBody.Value.
			Content["application/json"].Schema.Value.Properties["digest"].Value
		if len(comparedDigest.AllOf) != 0 || len(comparedDigest.OneOf) != 2 {
			t.Fatalf("expected the comparison to expose both Digest branches")
		}
		if len(newProperty.AllOf) != 1 {
			t.Fatal("comparison changed the original Digest wrapper")
		}

		const shortDigest = "sha256:abc123"
		if err := oldProperty.VisitJSON(shortDigest); err != nil {
			t.Fatalf("baseline rejected %q: %v", shortDigest, err)
		}
		if err := newProperty.VisitJSON(shortDigest); err == nil {
			t.Fatalf("candidate accepted %q", shortDigest)
		}
		t.Logf("%s passes the baseline and fails the candidate", shortDigest)

		validDigest := "sha256:" + strings.Repeat("a", 64)
		for _, schema := range []*openapi3.Schema{oldProperty, newProperty} {
			if err := schema.VisitJSON(validDigest); err != nil {
				t.Fatalf("expected both schemas to accept a valid digest: %v", err)
			}
		}

		changes := compareAllOfSpecs(t, base, rev)
		if len(changes) != 1 || changes[0].ID != "request-property-referenced-constraint-tightened" ||
			changes[0].Schema != "EvidenceMapping" || !strings.Contains(changes[0].Text, "digest") ||
			!strings.Contains(changes[0].Text, "sha256:0") {
			t.Errorf("expected one Digest tightening with a counterexample, got %+v", changes)
		}
		assertAllOfExitCode(t, basePath, revPath, 1)
	})

	t.Run("equivalent_url", func(t *testing.T) {
		const pattern = `^[a-zA-Z][a-zA-Z0-9+.-]*:[^\s]+$`
		basePath := writeAllOfSpec(t, openapi3.Schemas{
			"Entity": allOfStableObject("uri", allOfPattern(pattern)),
		})
		revPath := writeAllOfSpec(t, openapi3.Schemas{
			"Entity": allOfStableObject("uri", allOfReferenceWrapper("URL")),
			"URL":    allOfPattern(pattern).NewRef(),
		})
		base := loadAllOfSpec(t, basePath)
		rev := loadAllOfSpec(t, revPath)
		original := rev.Components.Schemas["Entity"].Value.Properties["uri"].Value
		if len(original.AllOf) != 1 || original.AllOf[0].Ref != "#/components/schemas/URL" {
			t.Fatalf("expected the projected URL reference, got %+v", original.AllOf)
		}
		if changes := compareAllOfSpecs(t, base, rev); len(changes) != 0 {
			t.Errorf("an equivalent reference should produce no errors, got %+v", changes)
		}
		if len(original.AllOf) != 1 {
			t.Error("comparison changed the loaded candidate's property schema")
		}
		assertAllOfExitCode(t, basePath, revPath, 0)
	})

	t.Run("nested_pattern_addition", func(t *testing.T) {
		baseline := allOfStableObject("nested", openapi3.NewObjectSchema().
			WithProperty("value", openapi3.NewStringSchema()))
		candidate := allOfStableObject("nested", openapi3.NewObjectSchema().
			WithProperty("value", allOfReferenceWrapper("Lowercase")))
		// The nested comparison must also terminate when this object references itself.
		for _, root := range []*openapi3.SchemaRef{baseline, candidate} {
			root.Value.Properties["next"] = &openapi3.SchemaRef{Ref: "#/components/schemas/Artifact"}
		}
		basePath := writeAllOfSpec(t, openapi3.Schemas{"Artifact": baseline})
		revPath := writeAllOfSpec(t, openapi3.Schemas{
			"Artifact":  candidate,
			"Lowercase": allOfPattern("^[a-z]+$").NewRef(),
		})
		changes := compareAllOfSpecs(t, loadAllOfSpec(t, basePath), loadAllOfSpec(t, revPath))
		if !slices.ContainsFunc(changes, func(c Change) bool {
			return c.Schema == "Artifact" && c.ID == checker.RequestPropertyPatternAddedId &&
				strings.Contains(c.Text, "nested/value")
		}) {
			t.Errorf("expected the existing pattern-added error for Artifact.nested/value, got %+v", changes)
		}
		assertAllOfExitCode(t, basePath, revPath, 1)
	})
}

func TestBreakingChangesPreservesOtherAllOfShapes(t *testing.T) {
	multiple := allOfReferenceWrapper("Lowercase")
	multiple.AllOf = append(multiple.AllOf, openapi3.NewStringSchema().NewRef())
	withRule := allOfReferenceWrapper("Lowercase")
	withRule.Type = openapi3.NewStringSchema().Type
	for _, tt := range []struct {
		name    string
		wrapper *openapi3.Schema
	}{
		{"multiple members", multiple},
		{"one inline member", &openapi3.Schema{AllOf: openapi3.SchemaRefs{allOfPattern("^[a-z]+$").NewRef()}}},
		{"reference with a sibling validation keyword", withRule},
	} {
		t.Run(tt.name, func(t *testing.T) {
			basePath := writeAllOfSpec(t, openapi3.Schemas{
				"Artifact": allOfStableObject("value", openapi3.NewStringSchema()),
			})
			revPath := writeAllOfSpec(t, openapi3.Schemas{
				"Artifact":  allOfStableObject("value", tt.wrapper),
				"Lowercase": allOfPattern("^[a-z]+$").NewRef(),
			})
			changes := compareAllOfSpecs(t, loadAllOfSpec(t, basePath), loadAllOfSpec(t, revPath))
			if hasID(changes, checker.RequestPropertyPatternAddedId) {
				t.Errorf("comparison unwrapped an unsupported schema: %+v", changes)
			}
		})
	}
}

const (
	digestFixtureGrammar = "^[a-z0-9]+(?:[+._-][a-z0-9]+)*:[a-zA-Z0-9=_-]+$"
	digestFixturePrefix  = "^(?:sha256|sha512|blake3):"
)

// allOfDigestTarget reproduces the projection's positive and negated branches.
// Both branches include the original lexical rule.
func allOfDigestTarget(known string) *openapi3.Schema {
	digest := openapi3.NewStringSchema()
	digest.OneOf = openapi3.SchemaRefs{
		(&openapi3.Schema{AllOf: openapi3.SchemaRefs{
			allOfPattern(digestFixtureGrammar).NewRef(),
			allOfPattern(known).NewRef(),
		}}).NewRef(),
		(&openapi3.Schema{AllOf: openapi3.SchemaRefs{
			allOfPattern(digestFixtureGrammar).NewRef(),
			(&openapi3.Schema{Not: allOfPattern(digestFixturePrefix).NewRef()}).NewRef(),
		}}).NewRef(),
	}
	return digest
}

func TestReferencedConstraintFallbackControls(t *testing.T) {
	for _, tt := range []struct {
		name   string
		known  string
		status string
	}{
		{"equivalent composition", digestFixturePrefix, "stable"},
		{"experimental tightening", "^(?:sha256:[a-f0-9]{64}|sha512:[a-f0-9]{128}|blake3:[a-f0-9]{64})$", "experimental"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := allOfStableObject("digest", allOfPattern(digestFixtureGrammar))
			candidate := allOfStableObject("digest", allOfReferenceWrapper("Digest"))
			base.Value.Extensions["x-status"] = tt.status
			candidate.Value.Extensions["x-status"] = tt.status
			basePath := writeAllOfSpec(t, openapi3.Schemas{"EvidenceMapping": base})
			revPath := writeAllOfSpec(t, openapi3.Schemas{
				"EvidenceMapping": candidate,
				"Digest":          allOfDigestTarget(tt.known).NewRef(),
			})
			assertAllOfExitCode(t, basePath, revPath, 0)
		})
	}
}

func TestReferencedConstraintFallbackSkipsAdditionalBranchRules(t *testing.T) {
	// An invalid pattern outside the recognized guards can make validation fail,
	// but that error is not evidence of a change in accepted values.
	target := allOfDigestTarget(digestFixturePrefix)
	target.OneOf[0].Value.Pattern = "["
	basePath := writeAllOfSpec(t, openapi3.Schemas{
		"EvidenceMapping": allOfStableObject("digest", allOfPattern(digestFixtureGrammar)),
	})
	revPath := writeAllOfSpec(t, openapi3.Schemas{
		"EvidenceMapping": allOfStableObject("digest", allOfReferenceWrapper("Digest")),
		"Digest":          target.NewRef(),
	})
	changes := compareAllOfSpecs(t, loadAllOfSpec(t, basePath), loadAllOfSpec(t, revPath))
	if hasID(changes, "request-property-referenced-constraint-tightened") {
		t.Errorf("fallback treated an unsupported branch as a proven tightening: %+v", changes)
	}
}

func TestReferencedConstraintFallbackAllowlistIsSchemaScoped(t *testing.T) {
	basePath := writeAllOfSpec(t, openapi3.Schemas{
		"EvidenceMapping": allOfStableObject("digest", allOfPattern(digestFixtureGrammar)),
		"OtherMapping":    allOfStableObject("digest", allOfPattern(digestFixtureGrammar)),
	})
	revPath := writeAllOfSpec(t, openapi3.Schemas{
		"EvidenceMapping": allOfStableObject("digest", allOfReferenceWrapper("Digest")),
		"OtherMapping":    allOfStableObject("digest", allOfReferenceWrapper("Digest")),
		"Digest":          allOfDigestTarget("^(?:sha256:[a-f0-9]{64}|sha512:[a-f0-9]{128}|blake3:[a-f0-9]{64})$").NewRef(),
	})
	for _, tt := range []struct {
		name    string
		entries string
		want    int
	}{
		{"one mapping", "request-property-referenced-constraint-tightened EvidenceMapping\n", 1},
		{"both mappings", "request-property-referenced-constraint-tightened EvidenceMapping\nrequest-property-referenced-constraint-tightened OtherMapping\n", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			allowPath := filepath.Join(t.TempDir(), "allow")
			if err := os.WriteFile(allowPath, []byte(tt.entries), 0o600); err != nil {
				t.Fatal(err)
			}
			code, err := runBreakingCheck(breakingCheckOpts{
				basePath: basePath, candidatePath: revPath, allowPath: allowPath,
			})
			if err != nil {
				t.Fatal(err)
			}
			if code != tt.want {
				t.Errorf("breaking-check exit code = %d, want %d", code, tt.want)
			}
		})
	}
}

func allOfPattern(pattern string) *openapi3.Schema {
	schema := openapi3.NewStringSchema()
	schema.Pattern = pattern
	return schema
}

func allOfReferenceWrapper(target string) *openapi3.Schema {
	return &openapi3.Schema{
		AllOf:       openapi3.SchemaRefs{{Ref: "#/components/schemas/" + target}},
		Description: "Field description retained alongside the reference.",
	}
}

func allOfStableObject(property string, schema *openapi3.Schema) *openapi3.SchemaRef {
	object := openapi3.NewObjectSchema().WithProperty(property, schema)
	object.Extensions = map[string]any{"x-status": "stable"}
	return object.NewRef()
}

func writeAllOfSpec(t *testing.T, schemas openapi3.Schemas) string {
	t.Helper()
	doc := &openapi3.T{
		OpenAPI:    "3.0.3",
		Info:       &openapi3.Info{Title: "Single-reference allOf test", Version: "1.0.0"},
		Paths:      openapi3.NewPaths(),
		Components: &openapi3.Components{Schemas: schemas},
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "openapi.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func loadAllOfSpec(t *testing.T, path string) *openapi3.T {
	t.Helper()
	spec, err := loadWrapped(path)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func compareAllOfSpecs(t *testing.T, base, rev *openapi3.T) []Change {
	t.Helper()
	changes, err := breakingChanges(base, rev)
	if err != nil {
		t.Fatal(err)
	}
	return changes
}

func assertAllOfExitCode(t *testing.T, basePath, revPath string, want int) {
	t.Helper()
	code, err := runBreakingCheck(breakingCheckOpts{basePath: basePath, candidatePath: revPath})
	if err != nil {
		t.Fatal(err)
	}
	if code != want {
		t.Errorf("breaking-check exit code = %d, want %d", code, want)
	}
}
