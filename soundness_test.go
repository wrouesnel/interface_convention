package interface_convention_test

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	ic "github.com/wrouesnel/interface_convention"
	"go.yaml.in/yaml/v4"
)

type animalType string

func (a animalType) IsValid() bool { return a != "" }

type animal interface{ Type() animalType }

type dog struct {
	Name  string
	Breed string
	Tags  map[string]int
	Pack  []animal
}

// cat has a field with the name of the discriminator.
type cat struct {
	Kind string `yaml:"type"`
	Name string
}

// fish has no defaults.
type fish struct{ Depth int }

// parrot is loaded from a scalar.
type parrot struct{ words string }

// herd is not a struct.
type herd []string

func (*dog) Type() animalType    { return "dog" }
func (*cat) Type() animalType    { return "cat" }
func (*fish) Type() animalType   { return "fish" }
func (*parrot) Type() animalType { return "parrot" }
func (*herd) Type() animalType   { return "herd" }

func (p *parrot) UnmarshalText(b []byte) error {
	p.words = string(b)
	return nil
}

func animals() []animal {
	return []animal{new(dog), new(cat), new(fish), new(parrot), new(herd)}
}

func animalDefaults(k animalType) ([]byte, error) {
	return []byte(map[animalType]string{
		"dog": "name: rex\nbreed: mutt\ntags: {a: 1}\n",
		"cat": "name: tom\n",
	}[k]), nil
}

func animalMapper(t *testing.T) ic.Mapper[animalType, animal] {
	t.Helper()
	p, err := ic.NewProvider(animals(), animalDefaults)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func loadAnimals(t *testing.T, in string, opts ...yaml.Option) ([]animal, error) {
	t.Helper()
	p := animalMapper(t)
	var out []animal
	err := yaml.Load([]byte(in), &out, append(opts, p.YamlOption(), p.DefaultYamlOption())...)
	return out, err
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got error %v, want it to contain %q", err, want)
	}
}

func wantEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

var defaultTags = map[string]int{"a": 1}

func TestLoad(t *testing.T) {
	rex := &dog{Name: "rex", Breed: "mutt", Tags: defaultTags}
	for _, tc := range []struct {
		name, in string
		want     []animal
	}{
		{"missing config", "- {type: dog}", []animal{rex}},
		{"null config", "- {type: dog, config: }", []animal{rex}},
		{"empty config", "- {type: dog, config: {}}", []animal{rex}},
		{"type is not a field", "- {type: cat}", []animal{&cat{Name: "tom"}}},
		{"field called type", "- {type: cat, config: {type: x}}", []animal{&cat{"x", "tom"}}},
		{"no defaults", "- {type: fish}\n- {type: fish, config: {depth: 2}}", []animal{&fish{}, &fish{2}}},
		{"scalar type", "- {type: parrot}\n- {type: parrot, config: hi}", []animal{&parrot{}, &parrot{"hi"}}},
		{"slice type", "- {type: herd}\n- {type: herd, config: [a]}", []animal{new(herd), &herd{"a"}}},
		{"null entry", "- {type: fish}\n- null", []animal{&fish{}, nil}},
		{"defaults are shallow", "- {type: dog, config: {tags: {b: 2}}}", []animal{
			&dog{Name: "rex", Breed: "mutt", Tags: map[string]int{"b": 2}},
		}},
		{"aliased type and config", "- {type: &t dog, config: &c {name: x}}\n- {type: *t, config: *c}", []animal{
			&dog{Name: "x", Breed: "mutt", Tags: defaultTags},
			&dog{Name: "x", Breed: "mutt", Tags: defaultTags},
		}},
		{"merged wrapper", "- &w {type: dog, config: {name: x}}\n- {<<: *w}", []animal{
			&dog{Name: "x", Breed: "mutt", Tags: defaultTags},
			&dog{Name: "x", Breed: "mutt", Tags: defaultTags},
		}},
		{"nested", "- {type: dog, config: {pack: [{type: dog, config: {name: pup}}, {type: cat}]}}", []animal{
			&dog{"rex", "mutt", defaultTags, []animal{
				&dog{Name: "pup", Breed: "mutt", Tags: defaultTags}, &cat{Name: "tom"},
			}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := loadAnimals(t, tc.in, yaml.WithKnownFields())
			if err != nil {
				t.Fatal(err)
			}
			wantEqual(t, got, tc.want)
		})
	}
}

// Values take precedence in the order: own keys, merged keys, defaults.
func TestDefaultsYieldToMerges(t *testing.T) {
	const anchors = "- {type: dog, config: &a {name: a}}\n- {type: dog, config: &b {name: b, breed: b}}\n"
	for in, want := range map[string]*dog{
		"{<<: *b}":                {Name: "b", Breed: "b", Tags: defaultTags},
		"{<<: *a}":                {Name: "a", Breed: "mutt", Tags: defaultTags},
		"{<<: [*a, *b]}":          {Name: "a", Breed: "b", Tags: defaultTags},
		"{<<: *b, name: own}":     {Name: "own", Breed: "b", Tags: defaultTags},
		"{<<: {name: i}}":         {Name: "i", Breed: "mutt", Tags: defaultTags},
		"{breed: own, <<: [*b]}":  {Name: "b", Breed: "own", Tags: defaultTags},
		"{name: own, breed: own}": {Name: "own", Breed: "own", Tags: defaultTags},
	} {
		t.Run(in, func(t *testing.T) {
			got, err := loadAnimals(t, anchors+"- {type: dog, config: "+in+"}")
			if err != nil {
				t.Fatal(err)
			}
			wantEqual(t, got[2], animal(want))
		})
	}
	_, err := loadAnimals(t, anchors+"- {type: dog, config: {<<: *a, <<: *b}}")
	wantErr(t, err, "already defined")
}

func TestLoadErrors(t *testing.T) {
	for in, want := range map[string]string{
		"- {type: dog, confg: {name: x}}":   "field confg not found",
		"- {type: dog, type: cat}":          "already defined",
		"- {config: {name: x}}":             "no content type could be found",
		"- {type: wolf}":                    "content type wolf cannot be mapped",
		"- foo":                             "cannot construct !!str",
		"- [type, dog]":                     "cannot construct !!seq",
		"- {type: [dog]}":                   "cannot construct !!seq",
		"- {type: dog, config: 5}":          "cannot construct !!int",
		"- {type: dog, config: {name: []}}": "cannot construct !!seq",
	} {
		t.Run(in, func(t *testing.T) {
			_, err := loadAnimals(t, "\n"+in)
			wantErr(t, err, want)
			wantErr(t, err, "line 2")
		})
	}
}

func TestExistingValue(t *testing.T) {
	p := animalMapper(t)
	for _, tc := range []struct {
		name string
		old  animal
		want animal
	}{
		{"same type is updated", &dog{Name: "old", Breed: "old"}, &dog{Name: "new", Breed: "old"}},
		{"other type is replaced", &cat{Name: "old"}, &dog{Name: "new"}},
		{"nil pointer is replaced", (*dog)(nil), &dog{Name: "new"}},
		{"nil is replaced", nil, &dog{Name: "new"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := struct{ A animal }{tc.old}
			err := yaml.Load([]byte("a: {type: dog, config: {name: new}}"), &v, p.YamlOption())
			if err != nil {
				t.Fatal(err)
			}
			wantEqual(t, v.A, tc.want)
		})
	}
}

func TestRoundTrip(t *testing.T) {
	p := animalMapper(t)
	in := []animal{&dog{Name: "a", Pack: []animal{&fish{1}}, Tags: defaultTags}, &cat{"k", "b"}, &herd{"x"}}
	out, err := yaml.Dump(in, p.YamlOption())
	if err != nil {
		t.Fatal(err)
	}
	var got []animal
	if err := yaml.Load(out, &got, p.YamlOption(), yaml.WithKnownFields()); err != nil {
		t.Fatal(err)
	}
	wantEqual(t, got, in)
}

func TestDefaultInterfaceFor(t *testing.T) {
	p := animalMapper(t)
	for k, want := range map[animalType]animal{
		"dog":  &dog{Name: "rex", Breed: "mutt", Tags: defaultTags},
		"fish": &fish{},
		"herd": new(herd),
	} {
		got, err := p.DefaultInterfaceFor(k)
		if err != nil {
			t.Fatal(err)
		}
		wantEqual(t, got, want)
	}
	noDefaults, err := ic.NewProvider(animals(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := noDefaults.DefaultInterfaceFor("dog")
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, got, animal(new(dog)))

	var unknown ic.ErrUnknownType
	if _, err := p.DefaultInterfaceFor("wolf"); !errors.As(err, &unknown) {
		t.Fatalf("got %v, want ErrUnknownType", err)
	}
}

type otherDog struct{}

func (*otherDog) Type() animalType { return "dog" }

func TestNew(t *testing.T) {
	p := animalMapper(t)
	d, err := ic.New[dog](p)
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, d.Name, "rex")
	if _, err := ic.New[fish](p); err != nil {
		t.Fatal(err)
	}

	only, err := ic.NewProvider([]animal{new(dog)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var unknown ic.ErrUnknownType
	if _, err := ic.New[cat](ic.Mapper[animalType, animal](only)); !errors.As(err, &unknown) {
		t.Fatalf("got %v, want ErrUnknownType", err)
	}
	_, err = ic.New[otherDog](p)
	wantErr(t, err, "otherDog")
}

func TestNewProviderSamples(t *testing.T) {
	p, err := ic.NewProvider([]animal{(*dog)(nil)}, animalDefaults)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DefaultInterfaceFor("dog"); err != nil {
		t.Fatal(err)
	}
	_, err = ic.NewProvider([]animal{nil}, animalDefaults)
	wantErr(t, err, "nil")
	p, err = ic.NewProvider([]animal{new(dog), new(otherDog)}, animalDefaults)
	wantErr(t, err, "collision")
	if p != nil {
		t.Fatal("want no provider after a collision")
	}
}

func TestNewProviderDefaults(t *testing.T) {
	missing := errors.New("missing")
	p, err := ic.NewProvider(animals(), func(k animalType) ([]byte, error) {
		if k == "cat" {
			return nil, missing
		}
		return animalDefaults(k)
	})
	if !errors.Is(err, missing) {
		t.Fatalf("got %v, want the missing default to be reported", err)
	}
	if p == nil {
		t.Fatal("want a provider which works without the missing default")
	}
	if _, err := p.DefaultInterfaceFor("cat"); err != nil {
		t.Fatal(err)
	}

	for doc, want := range map[string]string{
		"":            "",
		"# comment\n": "",
		"null\n":      "",
		"{}\n":        "",
		"[a]\n":       "must be a mapping",
		"text\n":      "must be a mapping",
		"a: [\n":      "could not load",
	} {
		t.Run(doc, func(t *testing.T) {
			p, err := ic.NewProvider([]animal{new(dog)}, func(animalType) ([]byte, error) { return []byte(doc), nil })
			if want != "" {
				wantErr(t, err, want)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := p.DefaultInterfaceFor("dog")
			if err != nil {
				t.Fatal(err)
			}
			wantEqual(t, got, animal(new(dog)))
		})
	}
}

func TestCommonProviderPanicsWithoutDefaults(t *testing.T) {
	defer func() {
		err, _ := recover().(error)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("got %v, want fs.ErrNotExist", err)
		}
	}()
	ic.CommonProvider(animals, fstest.MapFS{"dog.yml": {Data: []byte("name: x")}})
}

func TestDefaultUnmarshaler(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Load([]byte("name: rex"), &doc); err != nil {
		t.Fatal(err)
	}
	dogType := reflect.TypeFor[dog]()
	for _, node := range []*yaml.Node{&doc, doc.Content[0]} {
		var got dog
		if err := yaml.Load([]byte("breed: x"), &got, ic.DefaultUnmarshaler(dogType, node)); err != nil {
			t.Fatal(err)
		}
		wantEqual(t, got, dog{Name: "rex", Breed: "x"})
	}
	if doc.Content[0].Anchor != "" {
		t.Fatal("the defaults were modified")
	}
	var got dog
	if err := yaml.Load([]byte("breed: x"), &got, ic.DefaultUnmarshaler(dogType, nil)); err != nil {
		t.Fatal(err)
	}
	wantErr(t, yaml.Load([]byte("breed: x"), &got,
		ic.DefaultUnmarshaler(dogType, &yaml.Node{Kind: yaml.SequenceNode})), "must be a mapping")
}

// The cause must be reported even if the node cannot be shown.
func TestUnmarshalErrorKeepsCause(t *testing.T) {
	cause := errors.New("the cause")
	for _, node := range []*yaml.Node{
		nil,
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "x"},
		{Kind: yaml.MappingNode, Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "k"},
			{Kind: yaml.ScalarNode, Tag: "!!int", Value: "x"},
		}},
	} {
		err := &ic.UnmarshalError{Node: node, Err: cause}
		wantErr(t, err, "the cause")
		if !errors.Is(err, cause) {
			t.Fatal("want the cause to be wrapped")
		}
	}
}

func TestMapperLookups(t *testing.T) {
	p := animalMapper(t)
	typ, err := p.TypeFor("dog")
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, typ, reflect.TypeFor[dog]())
	got, err := p.InterfaceFor("dog")
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, got, animal(new(dog)))

	var unknown ic.ErrUnknownType
	if _, err := p.TypeFor("wolf"); !errors.As(err, &unknown) {
		t.Fatalf("got %v, want ErrUnknownType", err)
	}
	if _, err := p.InterfaceFor("wolf"); !errors.As(err, &unknown) {
		t.Fatalf("got %v, want ErrUnknownType", err)
	}
	wantErr(t, unknown, "wolf")

	wantEqual(t, p.DiscriminantFor(new(cat)), animalType("cat"))
	wantEqual(t, p.DiscriminantFor(nil), animalType(""))
	wantEqual(t, len(p.Names()), len(animals()))
	wantEqual(t, len(p.Types()), len(animals()))
}

// Providers are shared, so loading must not modify the defaults. Run with -race.
func TestConcurrentUse(t *testing.T) {
	p := animalMapper(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				var got []animal
				err := yaml.Load([]byte("- {type: dog, config: {<<: {name: x}}}"), &got,
					p.YamlOption(), p.DefaultYamlOption())
				if err != nil || got[0].(*dog).Name != "x" || got[0].(*dog).Breed != "mutt" {
					t.Errorf("got %v, %v", got, err)
				}
				if _, err := p.DefaultInterfaceFor("dog"); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
}
