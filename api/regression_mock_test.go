package api

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func TestRegressionMock(t *testing.T) {
	if mockSrv == nil {
		t.Skip("requires the in-process SharePoint mock")
	}
	checkClient(t)

	web := NewSP(spClient).Web()
	siteRelURL := getRelativeURL(spClient.AuthCnfg.GetSiteURL())

	t.Run("ListsAddWithURIKeepsConfig", func(t *testing.T) {
		lists := web.Lists().Conf(HeadersPresets.Nometadata)
		metadata := map[string]any{"Description": "regression"}
		uri := "regr-" + uuid.New().String()[:8]
		if _, err := lists.AddWithURI("Regression "+uri, uri, metadata); err != nil {
			t.Fatal(err)
		}
		if lists.config != HeadersPresets.Nometadata {
			t.Error("caller's config is modified")
		}
		if !reflect.DeepEqual(metadata, map[string]any{"Description": "regression"}) {
			t.Errorf("caller's metadata is modified: %v", metadata)
		}
		if err := web.Lists().GetByTitle("Regression " + uri).Delete(); err != nil {
			t.Error(err)
		}
	})

	t.Run("GroupsAddKeepsMetadata", func(t *testing.T) {
		name := "Regression " + uuid.New().String()
		metadata := map[string]any{"Description": "regression"}
		data, err := web.SiteGroups().Add(name, metadata)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(metadata, map[string]any{"Description": "regression"}) {
			t.Errorf("caller's metadata is modified: %v", metadata)
		}

		// SetOwner must not modify the caller's group modifiers
		group := web.SiteGroups().GetByName(name)
		mg, err := web.AssociatedGroups().Members().Select("Id").Get()
		if err != nil {
			t.Fatal(err)
		}
		if err := group.SetOwner(mg.Data().ID); err != nil {
			t.Error(err)
		}
		if len(group.modifiers.Get()) != 0 {
			t.Errorf("caller's modifiers are modified: %v", group.modifiers.Get())
		}

		if err := web.SiteGroups().RemoveByID(data.Data().ID); err != nil {
			t.Error(err)
		}
	})

	t.Run("EnsureFolderByPathAbsolute", func(t *testing.T) {
		guid := uuid.New().String()
		absURL := siteRelURL + "/Shared Documents/" + guid + "/sub folder"
		if _, err := web.EnsureFolderByPath(absURL); err != nil {
			t.Fatal(err)
		}
		data, err := web.GetFolder(absURL).Get()
		if err != nil {
			t.Fatal(err)
		}
		if data.Data().ServerRelativeURL != absURL {
			t.Errorf("unexpected folder URL: %s", data.Data().ServerRelativeURL)
		}
		// Relative paths keep working
		if _, err := web.EnsureFolderByPath("Shared Documents/" + guid + "/relative"); err != nil {
			t.Error(err)
		}
		if _, err := web.GetFolder(absURL[:strings.LastIndex(absURL, "/")] + "/relative").Get(); err != nil {
			t.Error(err)
		}
		if err := web.GetFolder(siteRelURL + "/Shared Documents/" + guid).Delete(); err != nil {
			t.Error(err)
		}
	})

	t.Run("GetItemKeepsContext", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		folder := web.GetFolder("Shared Documents").Conf(&RequestConfig{Context: ctx})
		if _, err := folder.GetItem(); err == nil || !strings.Contains(err.Error(), "context canceled") {
			t.Errorf("context is not applied: %v", err)
		}
		file := web.GetFile("Shared Documents/any.txt").Conf(&RequestConfig{Context: ctx})
		if _, err := file.GetItem(); err == nil || !strings.Contains(err.Error(), "context canceled") {
			t.Errorf("context is not applied: %v", err)
		}
	})

	t.Run("UpdateItemFromToURL", func(t *testing.T) {
		title := "Regression /Items/ " + uuid.NewString()
		if _, err := web.Lists().Add(title, nil); err != nil {
			t.Fatal(err)
		}
		list := web.Lists().GetByTitle(title)
		item, err := list.Items().Add([]byte(`{"Title":"before"}`))
		if err != nil {
			t.Fatal(err)
		}
		endpoint := list.Items().GetByID(item.Data().ID).ToURL()
		if _, err := NewItem(spClient, endpoint, nil).Update([]byte(`{"Title":"after"}`)); err != nil {
			t.Fatal(err)
		}
		updated, err := list.Items().GetByID(item.Data().ID).Get()
		if err != nil || updated.Data().Title != "after" {
			t.Fatalf("updated item = %s, %v", updated, err)
		}
	})

	t.Run("RecordsKeepItemModifiers", func(t *testing.T) {
		fileName := "regr-" + uuid.New().String() + ".txt"
		folder := web.GetFolder("Shared Documents")
		if _, err := folder.Files().Add(fileName, []byte("x"), true); err != nil {
			t.Fatal(err)
		}
		file := web.GetFile("Shared Documents/" + fileName)
		defer func() {
			if err := file.Delete(); err != nil {
				t.Error(err)
			}
		}()
		fields := NewItem(spClient, file.ToURL()+"/ListItemAllFields", nil)
		if _, err := fields.Update([]byte(`{"Title":"edited"}`)); err != nil {
			t.Fatal(err)
		}
		updated, err := fields.Select("Title").Get()
		if err != nil || updated.Data().Title != "edited" {
			t.Fatalf("updated ListItemAllFields = %s, %v", updated, err)
		}
		item, err := file.GetItem()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := item.Records().RecordDate(); err != nil {
			t.Error(err)
		}
		if len(item.modifiers.Get()) != 0 {
			t.Errorf("caller's modifiers are modified: %v", item.modifiers.Get())
		}
		if err := item.Records().Declare(); err != nil {
			t.Error(err)
		}
		if len(item.modifiers.Get()) != 0 {
			t.Errorf("caller's modifiers are modified: %v", item.modifiers.Get())
		}
		if err := item.Records().Undeclare(); err != nil {
			t.Error(err)
		}
	})

	t.Run("WebPropsSpecialChars", func(t *testing.T) {
		value := `a & b < c > "d" 'e' {{.ID}} {{` + "\nline2\ttab"
		props := web.AllProps()
		if err := props.Set("test_gosip_regression", value); err != nil {
			if strings.Contains(err.Error(), "System.UnauthorizedAccessException") {
				t.Skip("no script site")
			}
			t.Fatal(err)
		}
		res, err := props.GetProps([]string{"test_gosip_regression"})
		if err != nil {
			t.Fatal(err)
		}
		if res["test_gosip_regression"] != value {
			t.Errorf("unexpected value: %q", res["test_gosip_regression"])
		}
	})

	t.Run("ChangesNextPageKeepsQuery", func(t *testing.T) {
		token, err := web.Changes().GetCurrentToken()
		if err != nil {
			t.Fatal(err)
		}
		listURI := siteRelURL + "/Shared%20Documents"
		list := web.GetList(listURI)
		if _, err := list.RootFolder().Folders().Add("regr-" + uuid.New().String()); err != nil {
			t.Fatal(err)
		}
		if _, err := list.RootFolder().Folders().Add("regr-" + uuid.New().String()); err != nil {
			t.Fatal(err)
		}
		query := &ChangeQuery{ChangeTokenStart: token, Web: true, Item: true, Add: true}
		page, err := web.Changes().Top(1).GetChanges(query)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Data()) == 0 {
			t.Skip("no changes")
		}
		if _, err := page.GetNextPage(); err != nil {
			t.Error(err)
		}
		if query.ChangeTokenStart != token {
			t.Error("caller's query is modified")
		}
		// No query, must not panic
		page, err = web.Changes().Top(1).GetChanges(nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Data()) > 0 {
			_, _ = page.GetNextPage()
		}
	})
}

func TestRegressionTaxonomy(t *testing.T) {
	checkClient(t)

	taxonomy := NewSP(spClient).Taxonomy()
	lang, err := getDefaultLang(taxonomy)
	if err != nil {
		t.Fatal(err)
	}

	groupGUID := uuid.New().String()
	groupName := `R&D <"Group"> {{.ID}} ` + groupGUID[:8]
	group, err := taxonomy.Stores().Default().Groups().Add(groupName, groupGUID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := taxonomy.Stores().Default().Groups().GetByID(groupGUID).Delete(); err != nil {
			t.Error(err)
		}
	}()
	if group["Name"] != groupName {
		t.Errorf("unexpected group name: %v", group["Name"])
	}

	setGUID := uuid.New().String()
	if _, err := taxonomy.Stores().Default().Groups().GetByID(groupGUID).Sets().Add("Set "+setGUID, setGUID, lang); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := taxonomy.Stores().Default().Sets().GetByID(setGUID).Delete(); err != nil {
			t.Error(err)
		}
	}()
	termGUID := uuid.New().String()
	termName := "Term 'quoted' {{.ID}} " + termGUID[:8]
	terms := taxonomy.Stores().Default().Sets().GetByID(setGUID).Terms()
	term, err := terms.Add(termName, termGUID, lang)
	if err != nil {
		t.Fatal(err)
	}
	if term["Name"] != termName {
		t.Errorf("unexpected term name: %v", term["Name"])
	}

	// Concurrent use of the same builder entries (data race check with -race)
	t.Run("Concurrent", func(t *testing.T) {
		shared := terms.GetByID(termGUID)
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for range 8 {
			wg.Go(func() {
				if _, err := shared.Get(); err != nil {
					errs <- err
				}
				if _, err := terms.Get(); err != nil {
					errs <- err
				}
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
	})

	t.Run("UpdateSpecialChars", func(t *testing.T) {
		description := fmt.Sprintf("Line 1\nLine 2 <b>&amp;</b> {{ %s", termGUID[:4])
		if _, err := terms.GetByID(termGUID).Update(map[string]any{"Description": description}); err != nil {
			t.Fatal(err)
		}
		data, err := terms.GetByID(termGUID).Select("Description").Get()
		if err != nil {
			t.Fatal(err)
		}
		if data["Description"] != strings.ReplaceAll(description, "&amp;", "&") {
			t.Errorf("unexpected description: %q", data["Description"])
		}
	})
}
