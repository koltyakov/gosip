package spmock

import (
	"regexp"
	"strings"
	"time"
)

/* CSOM only members of SharePoint objects (REST members are shared via the REST registry) */

const csomRecordsTypeID = "{ea8e1356-5910-4e69-bc05-d0c30ed657fc}" // Microsoft.SharePoint.Client.RecordsRepository.Records

var ctIDPattern = regexp.MustCompile(`^0x([0-9A-Fa-f]{2})+$`)

func init() {
	// ContentTypeCollection.Add(ContentTypeCreationInformation)
	onCSOM("coll:contenttypes", "add", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		info := args.obj(0)
		owner, ok := cl.owner.(ctOwner)
		if info == nil || !ok {
			return nil, csomInvalidQuery("ContentTypeCreationInformation parameter is required.")
		}
		name, _ := info["Name"].(string)
		if strings.TrimSpace(name) == "" {
			return nil, &csomError{typeName: "System.ArgumentException", msg: "The content type name cannot be empty.", code: -2147024809}
		}
		for _, x := range owner.getCTs() {
			if strings.EqualFold(x.name, name) {
				return nil, errServer("A duplicate content type \"" + name + "\" was found.")
			}
		}
		available := owner.getCTs()
		switch o := owner.(type) {
		case *web:
			available = o.availableContentTypes()
		case *list:
			available = append(append([]*contentType{}, o.contentTypes...), o.web.availableContentTypes()...)
		}

		var parent *contentType
		id, _ := info["Id"].(string)
		if id != "" {
			if !ctIDPattern.MatchString(id) {
				return nil, &csomError{typeName: "System.ArgumentException", msg: "The content type ID is not valid: " + id, code: -2147024809}
			}
			if findCT(owner.getCTs(), id) != nil {
				return nil, errServer("A duplicate content type ID \"" + id + "\" was found.")
			}
			for _, x := range available {
				if len(x.id) < len(id) && strings.HasPrefix(strings.ToLower(id), strings.ToLower(x.id)) && (parent == nil || len(x.id) > len(parent.id)) {
					parent = x
				}
			}
			if parent == nil {
				return nil, errServer("The parent content type of the content type \"" + id + "\" does not exist.")
			}
		} else {
			parent, _ = info["ParentContentType"].(*contentType)
			if parent == nil {
				parent = findCT(available, "0x01")
			}
			if parent == nil {
				return nil, csomNullReference()
			}
			id = parent.id + "00" + strings.ToUpper(strings.ReplaceAll(newGUID(), "-", ""))
		}

		ct := &contentType{owner: owner, id: id, name: name, extra: map[string]any{}}
		ct.group, _ = info["Group"].(string)
		ct.description, _ = info["Description"].(string)
		if ct.group == "" {
			ct.group = "Custom Content Types"
		}
		for _, fl := range parent.fieldLinks {
			ct.addFieldLink(fl.field)
		}
		owner.setCTs(append(owner.getCTs(), ct))
		return ct, nil
	})

	// FieldLinkCollection.Add(FieldLinkCreationInformation)
	onCSOM("coll:fieldlinks", "add", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		info := args.obj(0)
		ct, ok := cl.owner.(*contentType)
		if info == nil || !ok {
			return nil, csomInvalidQuery("FieldLinkCreationInformation parameter is required.")
		}
		f, _ := info["Field"].(*field)
		if f == nil {
			if name, _ := info["FieldInternalName"].(string); name != "" {
				var fields []*field
				switch o := ct.owner.(type) {
				case *web:
					fields = o.fields
				case *list:
					fields = o.fields
				}
				f = findField(fields, func(x *field) bool { return strings.EqualFold(x.internalName, name) })
			}
		}
		if f == nil {
			return nil, &csomError{typeName: "System.ArgumentNullException", msg: "Value cannot be null.\r\nParameter name: Field", code: -2147467261}
		}
		for _, fl := range ct.fieldLinks {
			if strings.EqualFold(fl.id, f.id) {
				return nil, errServer("A duplicate field name \"" + f.internalName + "\" was found.")
			}
		}
		return ct.addFieldLink(f), nil
	})

	// Group.Owner = user or group
	onCSOMSet("group", "owner", func(cs *csomSession, g *group, _ string, v any) error {
		switch o := v.(type) {
		case *user:
			g.ownerID = o.id
		case *group:
			g.ownerID = o.id
		default:
			return &csomError{typeName: "System.ArgumentNullException", msg: "Value cannot be null.\r\nParameter name: value", code: -2147467261}
		}
		return nil
	})

	// PropertyValues.SetFieldValue(name, value)
	onCSOM("propertybag", "setfieldvalue", func(cs *csomSession, p *propertyBag, args csomArgs) (any, error) {
		key := args.str(0)
		if key == "" {
			return nil, &csomError{typeName: "System.ArgumentNullException", msg: "Value cannot be null.\r\nParameter name: fieldName", code: -2147467261}
		}
		if args.get(1) == nil {
			delete(p.values, key)
			switch o := p.owner.(type) {
			case *web:
				delete(o.bag, key)
			case *folder:
				delete(o.bag, key)
			case *file:
				delete(o.bag, key)
			}
			return noContent{}, nil
		}
		if p.readOnly || p.set == nil {
			return nil, errForbidden("Access denied.")
		}
		val := args.get(1)
		if t, ok := val.(time.Time); ok {
			val = spDate(t)
		}
		p.values[key] = val
		p.set(key, val)
		return noContent{}, nil
	})
	onCSOM("propertybag", "get_item,getfieldvalue", func(cs *csomSession, p *propertyBag, args csomArgs) (any, error) {
		return &value{name: args.str(0), v: p.values[args.str(0)]}, nil
	})
	onCSOM("propertybag", "fieldvalues", func(cs *csomSession, p *propertyBag, _ csomArgs) (any, error) {
		return &value{name: "FieldValues", v: p.values}, nil
	})

	// In place records management
	recordItem := func(args csomArgs) (*item, error) {
		it, ok := args.get(0).(*item)
		if !ok {
			return nil, &csomError{typeName: "System.ArgumentNullException", msg: "Value cannot be null.\r\nParameter name: item", code: -2147467261}
		}
		return it, nil
	}
	declare := func(it *item, date time.Time) {
		it.values["OData__vti_ItemDeclaredRecord"] = date.UTC()
		it.modified = time.Now().UTC()
		it.version++
	}
	onCSOMStatic(csomRecordsTypeID, "DeclareItemAsRecord", func(cs *csomSession, args csomArgs) (any, error) {
		it, err := recordItem(args)
		if err != nil {
			return nil, err
		}
		declare(it, time.Now().UTC().Truncate(time.Second))
		return noContent{}, nil
	})
	onCSOMStatic(csomRecordsTypeID, "DeclareItemAsRecordWithDeclarationDate", func(cs *csomSession, args csomArgs) (any, error) {
		it, err := recordItem(args)
		if err != nil {
			return nil, err
		}
		date, ok := args.get(1).(time.Time)
		if !ok {
			return nil, &csomError{typeName: "System.ArgumentException", msg: "Declaration date is required.", code: -2147024809}
		}
		declare(it, date)
		return noContent{}, nil
	})
	onCSOMStatic(csomRecordsTypeID, "UndeclareItemAsRecord", func(cs *csomSession, args csomArgs) (any, error) {
		it, err := recordItem(args)
		if err != nil {
			return nil, err
		}
		if it.values["OData__vti_ItemDeclaredRecord"] == nil {
			return noContent{}, nil // not a record, nothing to undeclare
		}
		it.values["OData__vti_ItemDeclaredRecord"] = nil
		it.modified = time.Now().UTC()
		it.version++
		return noContent{}, nil
	})
	onCSOMStatic(csomRecordsTypeID, "IsRecord", func(cs *csomSession, args csomArgs) (any, error) {
		it, err := recordItem(args)
		if err != nil {
			return nil, err
		}
		return &value{name: "IsRecord", v: it.values["OData__vti_ItemDeclaredRecord"] != nil}, nil
	})
}
