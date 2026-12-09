package spmock

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/xml"
	"io"
	"strings"
	"sync"
)

// SharePoint Online `/_api/$metadata` (EDMX) trimmed to entity and complex types
// of the namespaces the mock implements (SP, SP.UserProfiles, SP.Utilities,
// Microsoft.Office.Server.Search.REST, Microsoft.SharePoint.Webhooks).
// Source: github.com/koltyakov/sp-metadata (meta/spo.xml, 2024-09-25 snapshot).
//
//go:embed testdata/spo-metadata.xml.gz
var spoMetadataGz []byte

var spoMetadata = sync.OnceValue(func() []byte {
	r, err := gzip.NewReader(bytes.NewReader(spoMetadataGz))
	if err != nil {
		panic("spmock: can't read metadata: " + err.Error())
	}
	data, err := io.ReadAll(r)
	if err != nil {
		panic("spmock: can't read metadata: " + err.Error())
	}
	return data
})

// edmType is an EDMX entity or complex type definition
type edmType struct {
	Name    string
	Base    string
	Complex bool
	Props   map[string]string // property name -> Edm type
	Navs    map[string]bool
}

var edmTypes = sync.OnceValue(func() map[string]*edmType {
	doc := struct {
		Schemas []struct {
			Namespace string `xml:"Namespace,attr"`
			Entities  []struct {
				Name  string `xml:"Name,attr"`
				Base  string `xml:"BaseType,attr"`
				Props []struct {
					Name string `xml:"Name,attr"`
					Type string `xml:"Type,attr"`
				} `xml:"Property"`
				Navs []struct {
					Name string `xml:"Name,attr"`
				} `xml:"NavigationProperty"`
			} `xml:"EntityType"`
			Complex []struct {
				Name  string `xml:"Name,attr"`
				Props []struct {
					Name string `xml:"Name,attr"`
					Type string `xml:"Type,attr"`
				} `xml:"Property"`
			} `xml:"ComplexType"`
		} `xml:"DataServices>Schema"`
	}{}
	if err := xml.Unmarshal(spoMetadata(), &doc); err != nil {
		panic("spmock: can't parse metadata: " + err.Error())
	}
	res := map[string]*edmType{}
	for _, s := range doc.Schemas {
		for _, e := range s.Entities {
			t := &edmType{Name: s.Namespace + "." + e.Name, Base: e.Base, Props: map[string]string{}, Navs: map[string]bool{}}
			for _, p := range e.Props {
				t.Props[p.Name] = p.Type
			}
			for _, n := range e.Navs {
				t.Navs[n.Name] = true
			}
			res[t.Name] = t
		}
		for _, e := range s.Complex {
			t := &edmType{Name: s.Namespace + "." + e.Name, Complex: true, Props: map[string]string{}, Navs: map[string]bool{}}
			for _, p := range e.Props {
				t.Props[p.Name] = p.Type
			}
			res[t.Name] = t
		}
	}
	return res
})

// lookupEdmProperty finds a property (or navigation property) definition
// on a type including its base types. Navigation properties have empty type.
func lookupEdmProperty(typeName, prop string) (string, bool, bool) {
	types := edmTypes()
	for t := types[typeName]; t != nil; t = types[t.Base] {
		if typ, ok := t.Props[prop]; ok {
			return typ, false, true
		}
		if t.Navs[prop] {
			return "", true, true
		}
		if t.Base == "" {
			break
		}
	}
	return "", false, false
}

// edmTypeKnown reports whether the type is defined in the vendored metadata
func edmTypeKnown(typeName string) bool {
	_, ok := edmTypes()[strings.TrimSpace(typeName)]
	return ok
}
