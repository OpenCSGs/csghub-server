package types

import (
	"fmt"
	"reflect"
	"strings"
)

// FeatureType describes the value type of a feature gate entry.
type FeatureType string

const (
	FeatureTypeBoolean FeatureType = "boolean"
	FeatureTypeInt     FeatureType = "int"
)

// FeatureStatus describes the lifecycle state of a catalog entry.
type FeatureStatus string

const (
	FeatureStatusActive     FeatureStatus = "active"
	FeatureStatusDeprecated FeatureStatus = "deprecated"
)

// featureDefaultLanguage is used when a request asks for a language the
// catalog does not translate.
const featureDefaultLanguage = "en-US"

// FeatureDefinition identifies one license feature flag or numeric limit.
//
// All definitions live in feature_catalog.go; business code references those
// variables instead of raw keys. CSGHub keys are "<namespace>.<category>.<name>"; a
// product that owns a key segment (CSGLite, "lite") uses
// "<namespace>.<segment>.<name>". The namespace is "feature" for boolean
// flags and "quota" for integer limits.
type FeatureDefinition struct {
	Key          string
	Type         FeatureType
	DefaultValue any
}

type featureText struct {
	Name        string
	Description string
}

type featureCategory struct {
	ID   string
	Text map[string]featureText
}

type featureEntry struct {
	Definition FeatureDefinition
	Category   string
	Status     FeatureStatus
	Text       map[string]featureText
}

type featureProduct struct {
	Name       string
	KeyPrefix  string
	Categories []featureCategory
	Features   []featureEntry
}

type featureLookup struct {
	product *featureProduct
	entry   *featureEntry
}

// featureRegistry indexes the compiled catalog once at package load.
type featureRegistry struct {
	products    []featureProduct
	definitions []FeatureDefinition
	byKey       map[string]featureLookup
}

var registry = newFeatureRegistry(featureProducts())

func newFeatureRegistry(products []featureProduct) *featureRegistry {
	r := &featureRegistry{
		products: products,
		byKey:    make(map[string]featureLookup),
	}
	for p := range r.products {
		product := &r.products[p]
		for f := range product.Features {
			entry := &product.Features[f]
			r.definitions = append(r.definitions, entry.Definition)
			r.byKey[entry.Definition.Key] = featureLookup{product: product, entry: entry}
		}
	}
	return r
}

// FeatureDefinitions returns all registered feature flags and limits of every
// product in catalog order.
func FeatureDefinitions() []FeatureDefinition {
	return append([]FeatureDefinition(nil), registry.definitions...)
}

// FeatureDefinitionsForProduct returns the definitions of one license
// product, or nil when the product has no catalog.
func FeatureDefinitionsForProduct(product string) []FeatureDefinition {
	p := registry.product(product)
	if p == nil {
		return nil
	}
	definitions := make([]FeatureDefinition, 0, len(p.Features))
	for _, entry := range p.Features {
		definitions = append(definitions, entry.Definition)
	}
	return definitions
}

// featureProductOf returns the product that owns a registered key.
func featureProductOf(key string) string {
	lookup, ok := registry.byKey[key]
	if !ok {
		return ""
	}
	return lookup.product.Name
}

func (r *featureRegistry) product(name string) *featureProduct {
	for i := range r.products {
		if r.products[i].Name == name {
			return &r.products[i]
		}
	}
	return nil
}

// LicenseFeatureDefinitionResp is one catalog entry as listed to license
// issuers.
type LicenseFeatureDefinitionResp struct {
	Key          string        `json:"key"`
	Type         FeatureType   `json:"type"`
	DefaultValue any           `json:"default_value"`
	Product      string        `json:"product"`
	Category     string        `json:"category,omitempty"`
	CategoryName string        `json:"category_name,omitempty"`
	Status       FeatureStatus `json:"status"`
	Name         string        `json:"name"`
	Description  string        `json:"description"`
}

// LocalizedFeatureCatalog lists the catalog for license issuers. An empty
// product lists every product. The language is matched on the first tag of
// an Accept-Language value and falls back to en-US.
func LocalizedFeatureCatalog(product, acceptLanguage string) []LicenseFeatureDefinitionResp {
	lang := featureLanguage(acceptLanguage)
	var resp []LicenseFeatureDefinitionResp
	for _, p := range registry.products {
		if product != "" && p.Name != product {
			continue
		}
		categoryNames := make(map[string]string, len(p.Categories))
		for _, c := range p.Categories {
			categoryNames[c.ID] = localizedText(c.Text, lang).Name
		}
		for _, entry := range p.Features {
			text := localizedText(entry.Text, lang)
			resp = append(resp, LicenseFeatureDefinitionResp{
				Key:          entry.Definition.Key,
				Type:         entry.Definition.Type,
				DefaultValue: entry.Definition.DefaultValue,
				Product:      p.Name,
				Category:     entry.Category,
				CategoryName: categoryNames[entry.Category],
				Status:       entry.Status,
				Name:         text.Name,
				Description:  text.Description,
			})
		}
	}
	if resp == nil {
		resp = []LicenseFeatureDefinitionResp{}
	}
	return resp
}

func featureLanguage(acceptLanguage string) string {
	tag := acceptLanguage
	if i := strings.IndexAny(tag, ",;"); i >= 0 {
		tag = tag[:i]
	}
	return strings.TrimSpace(tag)
}

func localizedText(text map[string]featureText, lang string) featureText {
	if t, ok := text[lang]; ok {
		return t
	}
	return text[featureDefaultLanguage]
}

func ValidateFeatureCatalog(definitions []FeatureDefinition) error {
	seen := make(map[string]struct{}, len(definitions))
	for _, def := range definitions {
		if def.Key == "" {
			return fmt.Errorf("feature key is empty")
		}
		if _, ok := seen[def.Key]; ok {
			return fmt.Errorf("duplicate feature key %q", def.Key)
		}
		seen[def.Key] = struct{}{}
		switch def.Type {
		case FeatureTypeBoolean:
			if !strings.HasPrefix(def.Key, "feature.") {
				return fmt.Errorf("boolean feature %q must use feature.* namespace", def.Key)
			}
			if _, ok := def.DefaultValue.(bool); !ok {
				return fmt.Errorf("boolean feature %q must have bool default", def.Key)
			}
		case FeatureTypeInt:
			if !strings.HasPrefix(def.Key, "quota.") {
				return fmt.Errorf("integer limit %q must use quota.* namespace", def.Key)
			}
			if _, ok := def.DefaultValue.(int); !ok {
				return fmt.Errorf("integer limit %q must have int default", def.Key)
			}
		default:
			return fmt.Errorf("feature %q has unsupported type %q", def.Key, def.Type)
		}
	}
	return nil
}

func ValidateRegisteredDefinition(def FeatureDefinition) error {
	lookup, ok := registry.byKey[def.Key]
	if !ok {
		return fmt.Errorf("feature definition %q is not registered", def.Key)
	}
	if !reflect.DeepEqual(lookup.entry.Definition, def) {
		return fmt.Errorf("feature definition %q does not match registered catalog", def.Key)
	}
	return nil
}
