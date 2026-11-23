package interface_convention_test

import (
	"embed"
	"io/fs"
	"os"
	"sync"

	"github.com/wrouesnel/interface_convention"

	"github.com/samber/lo"
	"go.yaml.in/yaml/v4"
	. "gopkg.in/check.v1"
)

var _ = Suite(&ProviderSuite{})

type ProviderSuite struct {
}

// Basic set of interface convention functions
type Discriminant string

func (d Discriminant) IsValid() bool {
	return true
}

type I interface {
	Type() Discriminant
}

type S struct {
	S string `yaml:"s"`
}

func (s *S) Type() Discriminant {
	return "s-type"
}

type P struct{}

func (p *P) Type() Discriminant {
	return "p-type"
}

// M has several defaults, so the defaults' document has room to append to.
type M struct {
	A string `yaml:"a"`
	B string `yaml:"b"`
	C string `yaml:"c"`
}

func (m *M) Type() Discriminant {
	return "m-type"
}

type X struct{}

func (x *X) Type() Discriminant {
	return "x-type"
}

// jobDefaults is the packaged defaults for job configurations.
//
//go:embed testdata/defaults/*.yml
var defaults embed.FS

func Types() []I {
	return []I{
		new(S),
		new(P),
		new(X),
		new(M),
	}
}

type ListOf struct {
	ListOf []I `yaml:"list_of"`
}

func Provider() interface_convention.Mapper[Discriminant, I] {
	return interface_convention.CommonProvider(Types, lo.Must(fs.Sub(defaults, "testdata/defaults")))
}

// TestProvider tests that the basic decoding cycle with a provider works.
func (p *ProviderSuite) TestProviderGeneric(c *C) {
	loader := lo.Must(yaml.NewLoader(lo.Must(os.Open("testdata/test-provider.yml")),
		Provider().YamlOption(), Provider().DefaultYamlOption()))

	r := new(ListOf)
	err := loader.Load(&r)
	c.Assert(err, IsNil)

	// Check the list comes back sensibly
	c.Check(r.ListOf[0].(*P).Type(), Equals, Discriminant("p-type"))
	c.Check(r.ListOf[1].(*S).S, Equals, "default value")
	c.Check(r.ListOf[2].(*S).S, Equals, "non-default config")
	c.Check(r.ListOf[3].(*X).Type(), Equals, Discriminant("x-type"))
}

// TestDefaultInterfaceForConcurrently tests that defaults are applied by many goroutines at once
// (which share the defaults' document) without changing it.
func (p *ProviderSuite) TestDefaultInterfaceForConcurrently(c *C) {
	provider := Provider()
	const goroutines, iterations = 16, 100
	results := make(chan string, goroutines*iterations)
	var wg sync.WaitGroup
	for range goroutines {
		wg.Go(func() {
			for range iterations {
				value, err := provider.DefaultInterfaceFor("m-type")
				if err != nil {
					results <- err.Error()
					continue
				}
				m := value.(*M)
				results <- m.A + ", " + m.B + ", " + m.C
			}
		})
	}
	wg.Wait()
	close(results)
	for result := range results {
		c.Assert(result, Equals, "default a, default b, default c")
	}
}
