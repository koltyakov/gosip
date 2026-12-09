package csom

import (
	"bytes"
	"fmt"
	"text/template"
)

// Object CSOM XML object path node builder interface
type Object interface {
	String() string
	Template() string
	SetID(id int)
	GetID() int
	SetParentID(parentID int)
	GetParentID() int
	CheckErr() error
}

type object struct {
	template string
	id       int
	parentID int
	err      error
}

// NewObject creates CSOM XML object path node builder instance
func NewObject(template string) Object {
	o := &object{}
	o.template = template
	return o
}

// NewObjectProperty creates CSOM XML object path node builder instance
func NewObjectProperty(propertyName string) Object {
	return NewObject(fmt.Sprintf(`<Property Id="{{.ID}}" ParentId="{{.ParentID}}" Name="%s" />`, propertyName))
}

// NewObjectMethod creates CSOM XML object path node builder instance
func NewObjectMethod(methodName string, parameters []string) Object {
	params := ""
	for _, param := range parameters {
		params += param
	}
	return NewObject(fmt.Sprintf(`
		<Method Id="{{.ID}}" ParentId="{{.ParentID}}" Name="%s">
			<Parameters>%s</Parameters>
		</Method>
	`, methodName, trimMultiline(params)))
}

// NewObjectIdentity creates CSOM XML object path node builder instance
func NewObjectIdentity(identityPath string) Object {
	return NewObject(`<Identity Id="{{.ID}}" Name="` + identityPath + `" />`)
}

func (o *object) String() string {
	o.err = nil

	t, err := template.New("objectPath").Parse(o.template)
	if err != nil {
		o.err = err
		return o.template
	}

	data := &struct {
		ID       int
		ParentID int
	}{
		ID:       o.GetID(),
		ParentID: o.GetParentID(),
	}

	var tpl bytes.Buffer
	if err := t.Execute(&tpl, data); err != nil {
		o.err = err
		return o.template
	}

	return trimMultiline(tpl.String())
}

// Template template property getter
func (o *object) Template() string { return o.template }

// SetID sets ID
func (o *object) SetID(id int) { o.id = id }

// GetID gets ID
func (o *object) GetID() int { return o.id }

// SetParentID sets parent ID
func (o *object) SetParentID(parentID int) { o.parentID = parentID }

// GetParentID gets parent ID
func (o *object) GetParentID() int { return o.parentID }

// CheckErr checks errors
func (o *object) CheckErr() error { return o.err }

// clone returns a copy of the object, builder clones must not share mutable state
func (o *object) clone() *object {
	c := *o
	return &c
}
