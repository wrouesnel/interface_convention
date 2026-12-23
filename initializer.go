package interface_convention

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"reflect"
	"slices"

	"github.com/samber/lo"
	"go.uber.org/multierr"
	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/customtype"
)

// CommonMapper should be implemented by Mapper to allow Mappers to be nested.
type CommonMapper interface {
	// YamlOption provides the necessary interfaces for common YAML loading with the provider
	YamlOption() yaml.Option
	// DefaultYamlOption provides the necessary interfaces to load in-built defaults for subtypes
	DefaultYamlOption() yaml.Option
}

type Mapper[K Discriminator, T InterfaceType[K]] interface {
	CommonMapper
	// InterfaceFor returns a new interface type T for the given discriminant
	InterfaceFor(K) (T, error)
	// DefaultInterfaceFor returns a new interface type T for the given discriminant with default configuration applied
	DefaultInterfaceFor(K) (T, error)
	// DiscriminantFor returns the discriminant for the object of type T
	DiscriminantFor(T) K
	// Names returns the list of all known discriminant names
	Names() []K
	// Types returns the reflected types of all known disciminants
	Types() []reflect.Type
	// TypeFor returns the reflected type for the given discriminant
	TypeFor(K) (reflect.Type, error)
}

// provider provides a default implementation of a TypeMapper and DefaultsMapper
type provider[K Discriminator, T InterfaceType[K]] struct {
	// typeMap maps discriminants to types
	typeMap map[K]reflect.Type
	// discMap maps types to discriminants
	discMap map[reflect.Type]K
	// defaultsMap
	defaultsMap map[K]*yaml.Node
	// interfacers is the YAML custom marshaller/unmarshaller for the interface
	interfacers yaml.Option
	// defaulters are the YAML unmarshallers which apply a default merge tree
	defaulters yaml.Option
	// mappers are subordinate mapper instances which are providing decoding and defaults for
	// any nested interface types.
	mappers []CommonMapper
}

// NewProvider initializes a new object provider which can initialize objects with a given set of defaults. Errors are
// returned if a default file cannot be loaded, but the provider will be functional without those defaults. If a sample
// is nil, or a name collision in the discriminant is found, nil is returned as well as an error.
//
// An empty default file means that a type has no defaults.
func NewProvider[K Discriminator, T InterfaceType[K]](values []T, defaultFunc func(K) ([]byte, error), mappers ...CommonMapper) (*provider[K, T], error) {
	var err error
	var defaulters []customtype.Option

	typeMap := map[K]reflect.Type{}
	discMap := map[reflect.Type]K{}
	defaultsMap := map[K]*yaml.Node{}

	hasInvalidTypes := false
	for i, t := range values {
		sample := reflect.ValueOf(t)
		if !sample.IsValid() {
			err = multierr.Append(err, fmt.Errorf("sample %v is a nil interface", i))
			hasInvalidTypes = true
			continue
		}
		objectType := sample.Type()
		if objectType.Kind() == reflect.Pointer {
			objectType = objectType.Elem()
			if sample.IsNil() {
				t = reflect.New(objectType).Interface().(T)
			}
		}
		name := t.Type()

		if existingType, found := typeMap[name]; found {
			err = multierr.Append(err, fmt.Errorf("discriminant name collision: %v is identified with %v so %v cannot be registered", existingType.String(), name, objectType.String()))
			hasInvalidTypes = true
			continue
		}
		typeMap[name] = objectType
		discMap[objectType] = name

		if defaultFunc == nil {
			continue
		}
		// Build the default providers for the YAML
		defaultsNode, lerr := loadDefaults(name, defaultFunc)
		if lerr != nil {
			err = multierr.Append(err, fmt.Errorf("no default for type %v (%v) could be loaded: %w", objectType, name, lerr))
			continue
		}
		if defaultsNode != nil {
			defaultsMap[name] = defaultsNode
			defaulters = append(defaulters, defaultUnmarshaler(objectType, defaultsNode))
		}
	}

	if hasInvalidTypes {
		return nil, err
	}

	return &provider[K, T]{
		typeMap:     typeMap,
		discMap:     discMap,
		defaultsMap: defaultsMap,
		interfacers: InterfaceConvention[K, T](typeMap),
		defaulters:  yaml.WithPlugin(customtype.New(defaulters...)),
		mappers:     slices.Clone(mappers),
	}, err
}

// loadDefaults returns the mapping with the defaults for the given name, or nil if there are none.
func loadDefaults[K Discriminator](name K, defaultFunc func(K) ([]byte, error)) (*yaml.Node, error) {
	config, err := defaultFunc(name)
	if err != nil {
		return nil, err
	}
	node := new(yaml.Node)
	loader, err := yaml.NewLoader(bytes.NewReader(config), yaml.WithV4Defaults())
	if err != nil {
		return nil, err
	}
	if err := loader.Load(node); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("could not load built in default: %w", err)
	}
	return defaultsRoot(node)
}

// CommonProvider initializes a new object provider with defaults from the files named "<discriminant>.yml".
// Every type needs a file, which may be empty. It panics if the provider or any of the defaults cannot be loaded.
func CommonProvider[K Discriminator, T InterfaceType[K]](typesFn func() []T,
	defaults fs.FS, providers ...CommonMapper) Mapper[K, T] {

	p, err := NewProvider(typesFn(), func(discriminator K) ([]byte, error) {
		return fs.ReadFile(defaults, fmt.Sprintf("%v.yml", discriminator))
	}, providers...)
	if err != nil {
		panic(err)
	}
	return p
}

// YamlOption returns the provider's unified YAML decoding options
func (d *provider[K, T]) YamlOption() yaml.Option {
	options := []yaml.Option{}
	for _, mapper := range d.mappers {
		options = append(options, mapper.YamlOption())
	}
	options = append(options, d.interfacers)

	return yaml.Options(options...)
}

// YamlOption returns the provider's unified yaml default setting options
func (d *provider[K, T]) DefaultYamlOption() yaml.Option {
	options := []yaml.Option{}
	for _, mapper := range d.mappers {
		options = append(options, mapper.DefaultYamlOption())
	}

	options = append(options, d.defaulters)

	return yaml.Options(options...)
}

// TypeFor returns the reflected type for a given discriminant value
func (d *provider[K, T]) TypeFor(k K) (reflect.Type, error) {
	t, found := d.typeMap[k]
	if !found {
		return nil, ErrUnknownType{TypeName: fmt.Sprintf("%v", k), Interface: new(T)}
	}
	return t, nil
}

// InterfaceFor initializes a new empty object subtype which provides the overall interface.
// It specifically is so data - discriminator types - can instantiate objects indirectly.
func (d *provider[K, T]) InterfaceFor(k K) (T, error) {
	var result T
	t, found := d.typeMap[k]
	if !found {
		return result, ErrUnknownType{TypeName: fmt.Sprintf("%v", k), Interface: new(T)}
	}
	r := reflect.New(t).Interface()

	result = r.(T)

	return result, nil
}

// DefaultInterfaceFor initializes a new object subtype which implements the interface T
// and provides default configuration.
func (d *provider[K, T]) DefaultInterfaceFor(k K) (T, error) {
	var result T
	t, found := d.typeMap[k]
	if !found {
		return result, ErrUnknownType{TypeName: fmt.Sprintf("%v", k), Interface: new(T)}
	}
	r := reflect.New(t).Interface()

	defaultsNode, found := d.defaultsMap[k]
	if !found {
		// There are no defaults, so the new object is complete.
		return r.(T), nil
	}

	// Important: DefaultYamlOption is needed to get defaults to be applied.
	if err := defaultsNode.Load(r, d.YamlOption(), d.DefaultYamlOption()); err != nil {
		return result, err
	}

	result = r.(T)

	return result, nil
}

func (d *provider[K, T]) DiscriminantFor(i T) K {
	t := reflect.TypeOf(i)
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return d.discMap[t]
}

// Names returns the currently known names of types
func (d *provider[K, T]) Names() []K {
	return lo.MapToSlice(d.typeMap, func(key K, value reflect.Type) K {
		return key
	})
}

// Types returns the currently known types
func (d *provider[K, T]) Types() []reflect.Type {
	return lo.MapToSlice(d.typeMap, func(key K, value reflect.Type) reflect.Type {
		return value
	})
}

// New is the generic function to create a new object from provider with the correct type and default config when initialized
// by object type.
func New[E any, EP interface {
	InterfaceType[K]
	*E
}, U Mapper[K, T], K Discriminator, T InterfaceType[K]](provider U) (*E, error) {
	// Extract the type and load the defaults
	var sample E

	// Call the interface builder method...
	result, err := provider.DefaultInterfaceFor(EP(&sample).Type())
	if err != nil {
		return nil, err
	}
	// ...and then narrow the interface. This fails if another type is registered with the same discriminant.
	object, ok := any(result).(*E)
	if !ok {
		return nil, fmt.Errorf("%T is registered for %v, not %T", result, EP(&sample).Type(), &sample)
	}
	return object, nil
}
