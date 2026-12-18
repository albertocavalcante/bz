package publish

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// PlanBCRCatalog uses BCR version order and validates the proposed metadata
// against the pinned schema. It does not check archive origins or presubmits.
func PlanBCRCatalog(root *os.Root, release Release, archive io.Reader, template []byte) (CatalogPlan, error) {
	opts := CatalogOptions{Order: BCROrder, Template: template}
	return planCatalog(root, release, archive, opts, checkBCRMetadata)
}

// See schema/NOTICE for the upstream revision and digest.
//
//go:embed schema/metadata.schema.json
var bcrSchema []byte

var bcrMetadataSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	const id = "https://github.com/bazelbuild/bazel-central-registry/modules/metadata.schema.json"
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(bcrSchema))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	if err := c.AddResource(id, doc); err != nil {
		return nil, err
	}
	return c.Compile(id)
})

func checkBCRMetadata(raw []byte) error {
	schema, err := bcrMetadataSchema()
	if err != nil {
		return fmt.Errorf("compile BCR schema: %w", err)
	}
	// The typed registry.Metadata view drops fields such as deprecated and
	// do_not_notify, as well as private extensions that BCR might reject.
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	err = schema.Validate(doc)
	if v, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
		return fmt.Errorf("BCR schema: %s", metadataIssue(v))
	}
	return err
}

// Report a stable field and rule without echoing the rejected value.
// Validation order can differ between runs for objects with multiple errors.
func metadataIssue(v *jsonschema.ValidationError) string {
	if len(v.Causes) > 0 {
		var first string
		for _, cause := range v.Causes {
			if issue := metadataIssue(cause); first == "" || issue < first {
				first = issue
			}
		}
		return first
	}
	path := "/" + strings.Join(v.InstanceLocation, "/")
	switch k := v.ErrorKind.(type) {
	case *kind.Required:
		return fmt.Sprintf("missing required field %q", slices.Min(k.Missing))
	case *kind.AdditionalProperties:
		return fmt.Sprintf("unexpected field %q", slices.Min(k.Properties))
	case *kind.MinItems:
		return fmt.Sprintf("%s: expected at least %d item", path, k.Want)
	case *kind.Pattern:
		return fmt.Sprintf("%s: must match %s", path, k.Want)
	case *kind.Type:
		return fmt.Sprintf("%s: expected %s", path, strings.Join(k.Want, " or "))
	default:
		return fmt.Sprintf("%s: failed %s", path, strings.Join(k.KeywordPath(), "/"))
	}
}
