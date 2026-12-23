[![Build and Test](https://github.com/wrouesnel/interface_convention/actions/workflows/integration.yml/badge.svg)](https://github.com/wrouesnel/interface_convention/actions/workflows/integration.yml)
[![Coverage Status](https://coveralls.io/repos/github/wrouesnel/interface_convention/badge.svg?branch=main)](https://coveralls.io/github/wrouesnel/interface_convention?branch=main)

# Interface Convention

This is a helper package to simplify maintaining YAML based unmarshalling interfaces
which use type-discriminants when combined with a patched version of `go.yaml.in/yaml/v4`.

It allows you to express YAML configuration which looks like:

```yaml
my_object:
  contents:
  - type: interface_specialty_a
    config:
      specialA: hello
  - type: interface_specialty_b
    config:
      specialBInt: 10
```

and deserialize it in one shot to a Go struct:

```go
type SpecialtyType string

func (s SpecialtyType) IsValid() bool { return s != "" }

type InterfaceSpecialties interface {
	Type() SpecialtyType
}

type InterfaceSpecialtyA struct {
	SpecialA string `yaml:"specialA"`
}

func (*InterfaceSpecialtyA) Type() SpecialtyType { return "interface_specialty_a" }

type InterfaceSpecialtyB struct {
	SpecialBInt int `yaml:"specialBInt"`
}

func (*InterfaceSpecialtyB) Type() SpecialtyType { return "interface_specialty_b" }

type MyObject struct {
	Contents []InterfaceSpecialties `yaml:"contents"`
}

// Each type has its defaults in defaults/<type>.yml. The file may be empty.
//
//go:embed defaults/*.yml
var defaultFiles embed.FS

func load(input []byte) (*MyObject, error) {
	defaults, err := fs.Sub(defaultFiles, "defaults")
	if err != nil {
		return nil, err
	}
	provider := interface_convention.CommonProvider(func() []InterfaceSpecialties {
		return []InterfaceSpecialties{new(InterfaceSpecialtyA), new(InterfaceSpecialtyB)}
	}, defaults)

	var config struct {
		MyObject MyObject `yaml:"my_object"`
	}
	err = yaml.Load(input, &config, provider.YamlOption(), provider.DefaultYamlOption())
	return &config.MyObject, err
}
```

It does require some boilerplate to make this work, but once setup it will generally just work
and vastly eases complicated configuration schemes. For more than a few types, you want to use
`github.com/abice/go-enum` to define your enums.

## Rules

- `type` and `config` are the only keys allowed next to each other. Anything else is an error, so that
  a misspelled `config` is not mistaken for a missing one.
- A missing or null `config` is the same as an empty one: the defaults apply.
- An object's own keys take precedence over keys it merges with `<<`, and those take precedence over the
  defaults. A nested mapping replaces the default for its key as a whole.
- `CommonProvider` panics if a type has no defaults file, or if the file is invalid.

## Installation

The patched version of `go.yaml.in/yaml/v4` is selected with a `replace` directive. Go ignores those of
dependencies, so copy the one in this module's `go.mod` to your own.
