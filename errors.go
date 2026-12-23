package interface_convention

import (
	"fmt"

	"go.yaml.in/yaml/v4"
)

type ErrUnknownType struct {
	TypeName  string
	Interface interface{}
}

func (e ErrUnknownType) Error() string {
	return fmt.Sprintf("unknown object type for %T: %v", e.Interface, e.TypeName)
}

type UnmarshalError struct {
	Node *yaml.Node
	Err  error
}

func (u *UnmarshalError) Error() string {
	if u.Node == nil {
		return u.Err.Error()
	}
	message := fmt.Sprintf("Position: %v:%v\nError:%v\n", u.Node.Line, u.Node.Column, u.Err)

	// Show the content if possible, but never hide the actual error if it isn't.
	m := map[string]any{}
	if err := u.Node.Load(&m); err != nil {
		return message
	}
	b, err := yaml.Dump(m)
	if err != nil {
		return message
	}
	return message + string(b)
}

func (u *UnmarshalError) Unwrap() error {
	return u.Err
}
