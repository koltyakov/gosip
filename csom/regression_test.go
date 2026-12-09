package csom

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

type referenceAction struct {
	Action
	ref Object
}

func (a referenceAction) String() string {
	return fmt.Sprintf(`<Parameter ObjectPathId="%d" />`, a.ref.GetID())
}

type customObject struct{ Object }

func TestMixedGraphClone(t *testing.T) {
	for _, customAction := range []bool{false, true} {
		base := NewBuilder()
		web, _ := base.AddObject(NewObjectProperty("Web"), nil)
		fields, _ := base.AddObject(NewObjectProperty("Fields"), web)
		if customAction {
			base.AddAction(referenceAction{NewAction(""), fields}, web)
		} else {
			base.AddObject(customObject{NewObjectProperty("Field")}, fields)
		}
		clone := base.Clone()
		pkg, err := clone.Compile()
		if err != nil {
			t.Fatal(err)
		}
		if clone.GetObjects()[1] != web || fields.GetID() != 2 {
			t.Errorf("custom graph no longer shares source nodes: %s", pkg)
		}
		if customAction && !strings.Contains(pkg, `<Parameter ObjectPathId="2" />`) {
			t.Errorf("custom action refers to wrong object: %s", pkg)
		}
	}
}

func TestCloneWhileCompilingSource(t *testing.T) {
	base := NewBuilder()
	base.AddObject(NewObjectProperty("Web"), nil)
	base.AddAction(NewQueryWithProps(nil), nil)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if _, err := base.Compile(); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if pkg, err := base.Clone().Compile(); err != nil || !strings.Contains(pkg, `<Query Id="2" ObjectPathId="1">`) {
				t.Errorf("cloned query: %s, %v", pkg, err)
			}
		})
	}
	wg.Wait()
}

func TestTemplateParseErrors(t *testing.T) {
	t.Run("Object", func(t *testing.T) {
		o := NewObject(`<Property Id="{{.ID}}" Name="{{" />`)
		_ = o.String() // must not panic
		if o.CheckErr() == nil {
			t.Error("parse error is not captured")
		}
	})

	t.Run("Action", func(t *testing.T) {
		a := NewAction(`<Query Id="{{.ID}}" Name="{{" />`)
		_ = a.String() // must not panic
		if a.CheckErr() == nil {
			t.Error("parse error is not captured")
		}
	})

	t.Run("Compile", func(t *testing.T) {
		b := NewBuilder()
		b.AddObject(NewObjectMethod("GetByTitle", []string{`<Parameter Type="String">{{ broken</Parameter>`}), nil)
		b.AddAction(NewActionMethod("Update", []string{`<Parameter Type="String">}} {{</Parameter>`}), nil)
		if _, err := b.Compile(); err == nil {
			t.Error("parse errors are not surfaced by Compile")
		}
	})
}

func TestBuilderCloneIsolation(t *testing.T) {
	base := NewBuilder()
	web, _ := base.AddObject(NewObjectProperty("Web"), nil)
	lists, _ := base.AddObject(NewObjectProperty("Lists"), web)

	// Compiling a clone doesn't assign IDs to the source builder's objects
	c1 := base.Clone()
	c1.AddAction(NewQueryWithProps([]string{}), nil)
	pkg1, err := c1.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if web.GetID() != 0 || lists.GetID() != 0 {
		t.Error("clone compilation modified the source builder objects")
	}

	// Source builder object links are resolved in the clone
	c2 := base.Clone()
	c2.AddObject(NewObjectMethod("GetByTitle", []string{`<Parameter Type="String">A</Parameter>`}), lists)
	pkg2, err := c2.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pkg2, `<Method Id="3" ParentId="2" Name="GetByTitle">`) {
		t.Errorf("unexpected package: %s", pkg2)
	}
	if id, err := c2.GetObjectID(lists); err != nil || id != 2 {
		t.Errorf("unexpected object ID %d, %v", id, err)
	}

	// Clone of a clone resolves the original links too
	c3 := c2.Clone()
	c3.AddAction(NewQueryWithProps([]string{}), web)
	pkg3, err := c3.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pkg3, `<Query Id="4" ObjectPathId="1">`) {
		t.Errorf("unexpected package: %s", pkg3)
	}

	// The same output as with a fresh builder
	fresh := NewBuilder()
	fresh.AddObject(NewObjectProperty("Web"), nil)
	fresh.AddObject(NewObjectProperty("Lists"), nil)
	fresh.AddAction(NewQueryWithProps([]string{}), nil)
	pkgFresh, _ := fresh.Compile()
	if pkg1 != pkgFresh {
		t.Errorf("clone output differs:\n%s\n%s", pkg1, pkgFresh)
	}
}

func TestBuilderCloneConcurrent(t *testing.T) {
	base := NewBuilder()
	base.AddObject(NewObject(`<StaticMethod TypeId="{981cbc68-9edc-4f8d-872f-71146fcbb84f}" Name="GetTaxonomySession" Id="{{.ID}}" />`), nil)
	base.AddObject(NewObjectMethod("GetDefaultSiteCollectionTermStore", []string{}), nil)
	entry := base.Clone()
	entry.AddObject(NewObjectMethod("GetTermSet", []string{`<Parameter Type="String">a</Parameter>`}), nil)

	expected := ""
	{
		b := entry.Clone()
		b.AddAction(NewQueryWithProps([]string{}), nil)
		expected, _ = b.Compile()
	}

	var wg sync.WaitGroup
	results := make(chan string, 32)
	for range 32 {
		wg.Go(func() {
			b := entry.Clone()
			b.AddAction(NewQueryWithProps([]string{}), nil)
			pkg, err := b.Compile()
			if err != nil {
				t.Error(err)
			}
			results <- pkg
		})
	}
	wg.Wait()
	close(results)
	for pkg := range results {
		if pkg != expected {
			t.Errorf("unexpected package: %s", pkg)
		}
	}
}
