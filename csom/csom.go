// Package csom helps building CSOM XML requests
package csom

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Builder CSOM packages builder interface
type Builder interface {
	AddObject(object Object, parent Object) (Object, Object) // adds ObjectPath node to CSOM XML package
	AddAction(action Action, parent Object) (Action, Object) // adds Action node to CSOM XML package
	GetObjectID(object Object) (int, error)                  // gets provided object's ID, the object should be a pointer to already added ObjectPath node
	Compile() (string, error)                                // compiles CSOM XML package
	Clone() Builder                                          // returns object clone
	GetObjects() []Object                                    // get CSOM objects array
}

type builder struct {
	objects []*objectsEdge
	actions []*actionEdge
	// Compile assigns IDs and records template errors on nodes. Builders
	// sharing nodes through a legacy shallow clone share this lock too.
	compileMu *sync.Mutex

	// aliases maps objects of a builder this one was cloned from to their copies,
	// so the source builder's object links can be used with the clone
	aliases map[*object]*object
}

type objectsEdge struct {
	Current Object
	Parent  Object
}

type actionEdge struct {
	Action Action
	Object Object
}

// NewBuilder creates CSOM builder instance
func NewBuilder() Builder {
	b := &builder{compileMu: new(sync.Mutex)}
	b.AddObject(&current{}, nil)
	return b
}

// AddObject adds ObjectPath node to CSOM XML package
// returns added object instance link and parent object instance link
func (b *builder) AddObject(object Object, parent Object) (Object, Object) {
	parent = b.resolve(parent)
	if parent == nil && len(b.objects) > 0 {
		parent = b.objects[len(b.objects)-1].Current
	}
	b.objects = append(b.objects, &objectsEdge{
		Current: object,
		Parent:  parent,
	})
	return object, parent
}

// AddAction adds Action node to CSOM XML package
// returns added action instance link and parent object instance link
func (b *builder) AddAction(action Action, object Object) (Action, Object) {
	object = b.resolve(object)
	if object == nil && len(b.objects) > 0 {
		object = b.objects[len(b.objects)-1].Current
	}
	b.actions = append(b.actions, &actionEdge{
		Action: action,
		Object: object,
	})
	return action, object
}

// GetObjects gets CSOM builder objects array
func (b *builder) GetObjects() []Object {
	var objects []Object
	for _, edge := range b.objects {
		objects = append(objects, edge.Current)
	}
	return objects
}

// GetObjectID gets provided object's ID, the object should be a pointer to already added ObjectPath node
func (b *builder) GetObjectID(object Object) (int, error) {
	b.compileMu.Lock()
	defer b.compileMu.Unlock()
	object = b.resolve(object)
	_, err := b.compile()
	return object.GetID(), err
}

// Compile compiles CSOM XML package
func (b *builder) Compile() (string, error) {
	b.compileMu.Lock()
	defer b.compileMu.Unlock()
	return b.compile()
}

func (b *builder) compile() (string, error) {
	objects := ""
	actions := ""
	var errors []error
	for i, edge := range b.objects {
		if i > 1 {
			if edge.Parent.GetID() == 0 {
				edge.Parent.SetID(b.nextObjectID())
			}
		}
		if i > 0 {
			if edge.Current.GetID() == 0 {
				edge.Current.SetID(b.nextObjectID())
				edge.Current.SetParentID(edge.Parent.GetID())
			}
		}
		objects += edge.Current.String()
		if err := edge.Current.CheckErr(); err != nil {
			errors = append(errors, err)
		}
	}
	for _, edge := range b.actions {
		if edge.Action.GetID() == 0 {
			edge.Action.SetID(b.nextActionID())
			edge.Action.SetObjectID(edge.Object.GetID())
		}
		actions += edge.Action.String()
		if err := edge.Action.CheckErr(); err != nil {
			errors = append(errors, err)
		}
	}
	csomPkg := trimMultiline(`
		<Request xmlns="http://schemas.microsoft.com/sharepoint/clientquery/2009" SchemaVersion="15.0.0.0" LibraryVersion="16.0.0.0" ApplicationName="Gosip">
			<Actions>` + actions + `</Actions>
			<ObjectPaths>` + objects + `</ObjectPaths>
		</Request>
	`)
	csomPkg = strings.ReplaceAll(csomPkg, "<Parameters></Parameters>", "<Parameters />")
	if len(errors) > 0 {
		errStr := ""
		for i, e := range errors {
			if i > 0 {
				errStr += ", "
			}
			errStr += e.Error()
		}
		return csomPkg, fmt.Errorf("%s", errStr)
	}
	return csomPkg, nil
}

// Clone copies all nodes in a built-in graph, resolving source object links
// to their copies. A clone can compile independently of its source and siblings.
// If any node is custom, keep sharing the graph: references held by custom
// implementations must observe the compiled nodes' IDs.
func (b *builder) Clone() Builder {
	if b.hasCustomNodes() {
		return &builder{
			objects:   slices.Clone(b.objects),
			actions:   slices.Clone(b.actions),
			aliases:   b.aliases,
			compileMu: b.compileMu,
		}
	}
	b.compileMu.Lock()
	defer b.compileMu.Unlock()
	nb := &builder{
		compileMu: new(sync.Mutex),
		objects:   make([]*objectsEdge, 0, len(b.objects)),
		actions:   make([]*actionEdge, 0, len(b.actions)),
		aliases:   map[*object]*object{},
	}
	cloneObject := func(obj Object) Object {
		if o, ok := obj.(*object); ok && o != nil {
			if _, done := nb.aliases[o]; !done {
				nb.aliases[o] = o.clone()
			}
			return nb.aliases[o]
		}
		return obj // current is immutable
	}
	for _, edge := range b.objects {
		nb.objects = append(nb.objects, &objectsEdge{
			Current: cloneObject(edge.Current),
			Parent:  cloneObject(edge.Parent),
		})
	}
	for _, edge := range b.actions {
		act := edge.Action
		if a, ok := act.(*action); ok && a != nil {
			act = a.clone()
		}
		nb.actions = append(nb.actions, &actionEdge{
			Action: act,
			Object: cloneObject(edge.Object),
		})
	}
	// Transitive aliases: links from the builders the source was cloned from
	for orig, copied := range b.aliases {
		if c, ok := nb.aliases[copied]; ok {
			nb.aliases[orig] = c
		}
	}
	return nb
}

func (b *builder) hasCustomNodes() bool {
	isCustom := func(obj Object) bool {
		switch obj.(type) {
		case nil, *object, *current:
			return false
		default:
			return true
		}
	}
	for _, edge := range b.objects {
		if isCustom(edge.Current) || isCustom(edge.Parent) {
			return true
		}
	}
	for _, edge := range b.actions {
		if _, builtin := edge.Action.(*action); !builtin || isCustom(edge.Object) {
			return true
		}
	}
	return false
}

// resolve resolves an object link to the builder's own copy
func (b *builder) resolve(obj Object) Object {
	if o, ok := obj.(*object); ok && o != nil {
		if c, found := b.aliases[o]; found {
			return c
		}
	}
	return obj
}

// nextObjectID calculates the ID for the next object
func (b *builder) nextObjectID() int {
	nextID := 0
	for _, edge := range b.objects {
		if edge.Parent != nil && nextID <= edge.Parent.GetID() {
			nextID = edge.Parent.GetID() + 1
		}
		if nextID <= edge.Current.GetID() {
			nextID = edge.Current.GetID() + 1
		}
	}
	return nextID
}

// nextActionID calculates the ID for the next action
func (b *builder) nextActionID() int {
	nextID := b.nextObjectID()
	for _, edge := range b.actions {
		if nextID <= edge.Action.GetID() {
			nextID = edge.Action.GetID() + 1
		}
	}
	return nextID
}

// trimMultiline trims multiline package
func trimMultiline(multi string) string {
	res := ""
	for line := range strings.SplitSeq(multi, "\n") {
		res += strings.Trim(line, "\t")
	}
	return res
}
