// package interface_convention provides a convention for registering discriminated type serializations
// for interfaces, given a comparable type discriminator.
package interface_convention

import (
	"encoding"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/customtype"
)

// Discriminator is the type specification for how interface discriminators work.
type Discriminator interface {
	~string
	IsValid() bool
}

// InterfaceType is the interface to use for objects which implement the interface convention.
type InterfaceType[K Discriminator] interface {
	// Type returns the discriminant type identify of an instance
	Type() K
}

// discriminated is the representation of an interface value.
type discriminated struct {
	Type   yaml.Node
	Config yaml.Node
}

// InterfaceConvention generates a yaml.Option which provides a custom marshaller for the given interface,
// rather than concrete type.
//
// Values are represented as a mapping with the keys "type" and "config". Any other key is an error.
// A missing or null config is the same as an empty one.
func InterfaceConvention[K Discriminator, T InterfaceType[K]](typeMap map[K]reflect.Type) yaml.Option {
	return yaml.WithPlugin(customtype.New(interfaceConvention[K, T](typeMap)...))
}

func interfaceConvention[K Discriminator, T InterfaceType[K]](typeMap map[K]reflect.Type) []customtype.Option {
	// marshaler simply substitutes the object being encoded for a type discriminated version
	marshaler := func(i any) (any, error) {
		// type parameters guarantee this is valid
		ic := (i).(T)

		// Config must not have the type T, or this function would be called for it again.
		value := struct {
			Type   K
			Config any
		}{
			ic.Type(),
			i,
		}

		return value, nil
	}

	unmarshaler := func(out any, node *yaml.Node) error {
		// Let the library handle aliases, merge keys, and duplicate or unknown keys.
		var value discriminated
		if err := node.Load(&value, yaml.WithKnownFields()); err != nil {
			return err
		}
		var name string
		if !value.Type.IsZero() {
			if err := value.Type.Load(&name); err != nil {
				return err
			}
		}

		// If it's valid then the provider can supply it
		contentType := K(name)
		if name == "" || !contentType.IsValid() {
			return &UnmarshalError{
				Node: node,
				Err:  errors.New("no content type could be found"),
			}
		}

		concreteTyp, ok := typeMap[contentType]
		if !ok {
			return &UnmarshalError{
				Node: node,
				Err:  fmt.Errorf("content type %v cannot be mapped to any known type", contentType),
			}
		}

		// Unmarshal into an existing object if it has the requested type, otherwise make one.
		target := out.(*T)
		existing := reflect.ValueOf(*target)
		if !existing.IsValid() || existing.Type() != reflect.PointerTo(concreteTyp) || existing.IsNil() {
			*target = reflect.New(concreteTyp).Interface().(T)
		}

		// Replace the decoding context.
		return &yaml.SubstituteError{
			Node:        configNode(&value.Config, node, concreteTyp),
			Dereference: true,
		}
	}
	typ := reflect.TypeFor[T]()

	return []customtype.Option{
		customtype.WithMarshaler(typ, marshaler),
		customtype.WithUnmarshaler(typ, unmarshaler),
	}
}

// configNode returns the node to unmarshal into the given type. A missing or null config becomes an
// empty mapping where that is possible, so that defaults are applied.
func configNode(config, parent *yaml.Node, typ reflect.Type) *yaml.Node {
	value := config
	if value.Kind == yaml.AliasNode {
		value = value.Alias
	}
	if !value.IsZero() && value.ShortTag() != "!!null" {
		return config
	}
	isText := reflect.PointerTo(typ).Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
	if isText || typ.Kind() != reflect.Struct && typ.Kind() != reflect.Map {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: parent.Line, Column: parent.Column}
}

// DefaultUnmarshaler creates an unmarshaller which handles a custom reflect.Type
//
// The defaults are merged into the mapping which is being unmarshalled. Its own keys take precedence
// over keys which it merges from elsewhere, and those take precedence over the defaults. As with any YAML
// merge, a nested mapping replaces the default for its key as a whole.
func DefaultUnmarshaler(typ reflect.Type, defaults *yaml.Node) yaml.Option {
	return yaml.WithPlugin(customtype.New(defaultUnmarshaler(typ, defaults)))
}

func defaultUnmarshaler(typ reflect.Type, defaults *yaml.Node) customtype.Option {
	// Configure the default document as a defaults node (note: this assumes raw defaults - you will need more code
	// if you get fancy).
	const anchorName = "defaults"
	root, err := defaultsRoot(defaults)
	if root != nil {
		// Copy the node, so that the caller's is not changed.
		anchored := *root
		anchored.Anchor = anchorName
		root = &anchored
	}

	return customtype.WithUnmarshaler(typ, func(out any, node *yaml.Node) error {
		if err != nil {
			return fmt.Errorf("%v: %w", typ, err)
		}
		if root == nil || node.Kind != yaml.MappingNode {
			return &yaml.SubstituteError{Once: true}
		}

		// Notify the decoder to re-run decoding
		return &yaml.SubstituteError{
			Node: withMerge(node, &yaml.Node{Kind: yaml.AliasNode, Alias: root, Value: anchorName}),
			Once: true,
		}
	})
}

// defaultsRoot returns the mapping which holds the defaults, or nil if there are none.
func defaultsRoot(defaults *yaml.Node) (*yaml.Node, error) {
	if defaults != nil && defaults.Kind == yaml.DocumentNode {
		if len(defaults.Content) == 0 {
			return nil, nil
		}
		defaults = defaults.Content[0]
	}
	switch {
	case defaults == nil, defaults.IsZero(), defaults.ShortTag() == "!!null":
		return nil, nil
	case defaults.Kind != yaml.MappingNode:
		return nil, errors.New("defaults must be a mapping")
	}
	return defaults, nil
}

// withMerge returns a copy of the mapping which also merges source, with the lowest precedence.
//
// The content is always copied: node may be shared (i.e. the defaults' document, which many goroutines
// load at once).
func withMerge(node, source *yaml.Node) *yaml.Node {
	merged := *node
	merged.Content = slices.Clone(node.Content)

	// Only one merge key is allowed in a mapping, so extend the last one if there is any. An earlier one is
	// left in place, for the decoder to report.
	for i := len(merged.Content) - 2; i >= 0; i -= 2 {
		if merged.Content[i].ShortTag() != "!!merge" {
			continue
		}
		// Earlier sources take precedence.
		existing := merged.Content[i+1]
		sources := []*yaml.Node{existing}
		if existing.Kind == yaml.SequenceNode {
			sources = slices.Clone(existing.Content)
		}
		merged.Content[i+1] = &yaml.Node{
			Kind:    yaml.SequenceNode,
			Tag:     "!!seq",
			Content: append(sources, source),
			Line:    existing.Line,
			Column:  existing.Column,
		}
		return &merged
	}

	merged.Content = append(merged.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<", Line: node.Line, Column: node.Column},
		source)
	return &merged
}
