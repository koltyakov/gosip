package spmock

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// model is the in-memory state of a site collection
type model struct {
	site *Site

	id       string
	created  time.Time
	rootWeb  *web
	webs     map[string]*web // by lowercased server relative URL
	features []string        // site scoped activated features

	users      []*user
	groups     []*group
	nextUserID int
	roleDefs   []*roleDef

	changeSeq int64
	changes   []*change

	recycle []*recycleItem

	customActions  []*customAction
	eventReceivers []*eventReceiver

	// extension state owned by domain files
	ext map[string]any
}

type web struct {
	m                 *model
	id                string
	title             string
	description       string
	serverRelativeURL string
	webTemplate       string
	language          int
	created           time.Time
	parent            *web
	webs              []*web
	lists             []*list
	fields            []*field
	contentTypes      []*contentType
	bag               map[string]string
	rootFolder        *folder
	features          []string
	customActions     []*customAction
	eventReceivers    []*eventReceiver
	roles             *roleAssignments
	ownersGroup       *group
	membersGroup      *group
	visitorsGroup     *group
}

type list struct {
	web            *web
	id             string
	title          string
	description    string
	baseTemplate   int
	entityTypeName string
	created        time.Time
	rootFolder     *folder
	items          []*item
	nextID         int
	fields         []*field
	views          []*view
	contentTypes   []*contentType
	hidden         bool
	extra          map[string]any // other properties set via add/update
	roles          *roleAssignments
	modified       time.Time
}

type item struct {
	list          *list
	id            int
	guid          string
	values        map[string]any
	contentTypeID string
	created       time.Time
	modified      time.Time
	authorID      int
	editorID      int
	version       int
	file          *file
	folder        *folder
	attachments   []*attachment
	roles         *roleAssignments
	ext           map[string]any
}

type folder struct {
	web      *web
	id       string
	name     string
	parent   *folder
	folders  []*folder
	files    []*file
	list     *list // owning list (nil for web level folders)
	item     *item // list item (nil for list root folders)
	bag      map[string]any
	created  time.Time
	modified time.Time
	welcome  string
}

type file struct {
	folder         *folder
	id             string
	name           string
	content        []byte
	item           *item
	created        time.Time
	modified       time.Time
	checkOutType   int // 0 online, 2 none
	checkedOutBy   int
	checkInComment string
	level          int // 1 published, 2 draft, 255 checked out
	majorVersion   int
	minorVersion   int
	bag            map[string]any
	authorID       int
}

type attachment struct {
	item    *item
	name    string
	content []byte
}

type field struct {
	owner        any // *web or *list
	id           string
	title        string
	internalName string
	typeAsString string
	typeKind     int
	group        string
	description  string
	hidden       bool
	readOnly     bool
	required     bool
	schemaXML    string
	canBeDeleted bool
	fromBaseType bool
	extra        map[string]any
}

type view struct {
	list        *list
	id          string
	title       string
	defaultView bool
	personal    bool
	hidden      bool
	rowLimit    int
	viewQuery   string
	viewFields  []string
	extra       map[string]any
}

type contentType struct {
	owner       any // *web or *list
	id          string
	name        string
	description string
	group       string
	hidden      bool
	readOnly    bool
	sealed      bool
	fieldLinks  []*fieldLink
	extra       map[string]any
}

type fieldLink struct {
	ct    *contentType
	id    string
	name  string
	field *field
}

type user struct {
	m             *model
	id            int
	loginName     string
	title         string
	email         string
	principalType int // 1 user, 4 security group, 8 SharePoint group
	isSiteAdmin   bool
	hidden        bool
}

type group struct {
	m           *model
	id          int
	title       string
	description string
	ownerID     int // user or group ID
	users       []int
	extra       map[string]any
}

type roleDef struct {
	id           int
	name         string
	description  string
	roleTypeKind int
	order        int
	hidden       bool
	high, low    uint32
}

type roleAssignments struct {
	unique      bool
	assignments map[int][]int // principal ID -> role definition IDs
}

type change struct {
	seq        int64
	changeType int // 1 Add, 2 Update, 3 DeleteObject, ...
	objectType string
	webID      string
	listID     string
	itemID     int
	uniqueID   string
	time       time.Time
	token      string
}

type recycleItem struct {
	id          string
	title       string
	leafName    string
	dirName     string
	itemType    int
	size        int
	deletedDate time.Time
	deletedBy   *user
	web         *web
	restore     func() error
}

type customAction struct {
	id    string
	scope int
	props map[string]any
}

type eventReceiver struct {
	id    string
	props map[string]any
}

/* Model bootstrap */

func newModel(site *Site) *model {
	now := time.Now().UTC().Add(-24 * time.Hour)
	m := &model{
		site:       site,
		id:         newGUID(),
		created:    now,
		webs:       map[string]*web{},
		nextUserID: 6,
		ext:        map[string]any{},
	}
	m.roleDefs = defaultRoleDefs()

	// Built-in principals
	m.users = append(m.users,
		&user{m: m, id: 1, loginName: "i:0#.w|nt service\\spsearch", title: "System Account", principalType: 1, isSiteAdmin: true, hidden: true},
		&user{m: m, id: 3, loginName: "c:0(.s|true", title: "Everyone", principalType: 4},
		&user{m: m, id: 4, loginName: "c:0-.f|rolemanager|spo-grid-all-users/" + TenantID, title: "Everyone except external users", principalType: 4},
		&user{m: m, id: 5, loginName: "i:0#.f|membership|alex.wilber@contoso.onmicrosoft.com", title: "Alex Wilber", email: "alex.wilber@contoso.onmicrosoft.com", principalType: 1},
	)

	root := m.newWeb(nil, site.Path, "Mock Site", "STS#3")
	m.rootWeb = root

	root.ownersGroup = m.newGroup(root.title+" Owners", "Owners of the site")
	root.membersGroup = m.newGroup(root.title+" Members", "Members of the site")
	root.visitorsGroup = m.newGroup(root.title+" Visitors", "Visitors of the site")
	root.bag["vti_associateownergroup"] = strconv.Itoa(root.ownersGroup.id)
	root.bag["vti_associatemembergroup"] = strconv.Itoa(root.membersGroup.id)
	root.bag["vti_associatevisitorgroup"] = strconv.Itoa(root.visitorsGroup.id)
	root.bag["vti_associategroups"] = fmt.Sprintf("%d;%d;%d", root.membersGroup.id, root.visitorsGroup.id, root.ownersGroup.id)
	root.roles.assignments[root.ownersGroup.id] = []int{1073741829}
	root.roles.assignments[root.membersGroup.id] = []int{1073741830}
	root.roles.assignments[root.visitorsGroup.id] = []int{1073741826}

	return m
}

func (m *model) newWeb(parent *web, serverRelativeURL, title, template string) *web {
	w := &web{
		m:                 m,
		id:                newGUID(),
		title:             title,
		serverRelativeURL: serverRelativeURL,
		webTemplate:       strings.Split(template, "#")[0],
		language:          1033,
		created:           time.Now().UTC(),
		parent:            parent,
		bag: map[string]string{
			"vti_defaultlanguage": "en-us",
			"vti_approvallevels":  "Approved Rejected Pending\\ Review",
		},
		roles: &roleAssignments{assignments: map[int][]int{}},
	}
	w.rootFolder = &folder{web: w, id: newGUID(), name: lastPathPart(serverRelativeURL), created: w.created, modified: w.created, welcome: "SitePages/Home.aspx", bag: map[string]any{}}
	m.webs[strings.ToLower(serverRelativeURL)] = w
	if parent != nil {
		parent.webs = append(parent.webs, w)
		w.ownersGroup, w.membersGroup, w.visitorsGroup = parent.ownersGroup, parent.membersGroup, parent.visitorsGroup
	}

	w.fields = defaultWebFields(w)
	w.contentTypes = defaultContentTypes(w)

	docs := m.newList(w, "Documents", 101, "Shared Documents")
	docs.description = "Default document library"
	m.newList(w, "Site Pages", 119, "SitePages")
	mpg := m.newList(w, "Master Page Gallery", 116, "_catalogs/masterpage")
	mpg.hidden = true
	for _, name := range []string{"seattle.master", "oslo.master", "MyMasterPage.master"} {
		f, _ := m.addFile(mpg.rootFolder, name, []byte("<%@ Master language=\"C#\" %>"), true)
		f.level = 1
		f.majorVersion = 1
	}
	return w
}

// webByURL resolves a web by its server relative URL
func (m *model) webByURL(serverRelativeURL string) *web {
	return m.webs[strings.ToLower(strings.TrimSuffix(serverRelativeURL, "/"))]
}

func (m *model) webByID(id string) *web {
	for _, w := range m.webs {
		if strings.EqualFold(w.id, id) {
			return w
		}
	}
	return nil
}

// ensurePrincipal maps an authenticated principal to a site user
func (m *model) ensurePrincipal(p *Principal) *user {
	if p == nil {
		return m.users[0]
	}
	if u := m.userByLogin(p.LoginName); u != nil {
		return u
	}
	u := m.addUser(p.LoginName, p.Title, p.Email)
	u.isSiteAdmin = true
	return u
}

func (m *model) userByLogin(login string) *user {
	for _, u := range m.users {
		if strings.EqualFold(u.loginName, login) {
			return u
		}
	}
	return nil
}

func (m *model) userByID(id int) *user {
	for _, u := range m.users {
		if u.id == id {
			return u
		}
	}
	return nil
}

func (m *model) addUser(login, title, email string) *user {
	u := &user{m: m, id: m.nextUserID, loginName: login, title: title, email: email, principalType: 1}
	m.nextUserID++
	m.users = append(m.users, u)
	return u
}

func (m *model) newGroup(title, description string) *group {
	g := &group{m: m, id: m.nextUserID, title: title, description: description, extra: map[string]any{}}
	m.nextUserID++
	if len(m.groups) > 0 {
		g.ownerID = m.groups[0].id
	} else {
		g.ownerID = g.id
	}
	m.groups = append(m.groups, g)
	return g
}

func (m *model) groupByID(id int) *group {
	for _, g := range m.groups {
		if g.id == id {
			return g
		}
	}
	return nil
}

/* Lists, folders and files */

var nonURLChars = regexp.MustCompile(`[^A-Za-z0-9_]`)

func (m *model) newList(w *web, title string, template int, urlName string) *list {
	if urlName == "" {
		urlName = nonURLChars.ReplaceAllString(title, "")
		if urlName == "" {
			urlName = "list" + strconv.Itoa(len(w.lists)+1)
		}
		if template != 101 && template != 119 && template != 116 {
			urlName = "Lists/" + urlName
		}
		urlName = uniqueListURL(w, urlName)
	}
	l := &list{
		web:          w,
		id:           newGUID(),
		title:        title,
		baseTemplate: template,
		created:      time.Now().UTC(),
		modified:     time.Now().UTC(),
		nextID:       1,
		extra:        map[string]any{},
		roles:        &roleAssignments{assignments: map[int][]int{}},
	}
	l.entityTypeName = listEntityTypeName(urlName, template)

	// Folder structure
	parent := w.rootFolder
	parts := strings.Split(urlName, "/")
	for _, p := range parts[:len(parts)-1] {
		parent = ensureChildFolder(w, parent, p)
	}
	l.rootFolder = &folder{web: w, id: newGUID(), name: parts[len(parts)-1], parent: parent, list: l, created: l.created, modified: l.created, bag: map[string]any{}}
	parent.folders = append(parent.folders, l.rootFolder)

	l.fields = defaultListFields(l)
	l.contentTypes = defaultListContentTypes(l)
	l.views = []*view{{list: l, id: newGUID(), title: "All Items", defaultView: true, rowLimit: 30, viewFields: []string{"LinkTitle"}, extra: map[string]any{}}}
	if l.isLibrary() {
		l.views[0].title = "All Documents"
		l.views[0].viewFields = []string{"DocIcon", "LinkFilename", "Modified", "Editor"}
	}
	w.lists = append(w.lists, l)
	return l
}

func uniqueListURL(w *web, urlName string) string {
	candidate := urlName
	for i := 1; ; i++ {
		if w.m.folderByURL(w, w.serverRelativeURL+"/"+candidate) == nil {
			return candidate
		}
		candidate = urlName + strconv.Itoa(i)
	}
}

func listEntityTypeName(urlName string, template int) string {
	name := lastPathPart(urlName)
	name = strings.ReplaceAll(name, " ", "_x0020_")
	if template == 101 || template == 119 || template == 116 {
		return name
	}
	return name + "List"
}

func ensureChildFolder(w *web, parent *folder, name string) *folder {
	for _, f := range parent.folders {
		if strings.EqualFold(f.name, name) {
			return f
		}
	}
	f := &folder{web: w, id: newGUID(), name: name, parent: parent, created: time.Now().UTC(), modified: time.Now().UTC(), bag: map[string]any{}}
	parent.folders = append(parent.folders, f)
	return f
}

func (l *list) isLibrary() bool {
	return l.baseTemplate == 101 || l.baseTemplate == 119 || l.baseTemplate == 116 || l.baseTemplate == 109
}

func (l *list) baseType() int {
	if l.isLibrary() {
		return 1
	}
	return 0
}

func (l *list) itemEntityType() string {
	name := l.entityTypeName
	if !l.isLibrary() {
		name = strings.TrimSuffix(name, "List") + "ListItem"
	} else {
		name += "Item"
	}
	return "SP.Data." + strings.ReplaceAll(name, "_x0020_", "_x005f_x0020_x005f_")
}

func (l *list) itemByID(id int) *item {
	for _, it := range l.items {
		if it.id == id {
			return it
		}
	}
	return nil
}

func (l *list) serverRelativeURL() string { return l.rootFolder.serverRelativeURL() }

// newItem creates a list item with default system values
func (l *list) newItem(values map[string]any, author *user) *item {
	now := time.Now().UTC()
	it := &item{
		list:          l,
		id:            l.nextID,
		guid:          newGUID(),
		values:        map[string]any{},
		contentTypeID: "0x0100" + strings.ToUpper(strings.ReplaceAll(l.id, "-", "")),
		created:       now,
		modified:      now,
		version:       1,
		roles:         &roleAssignments{assignments: map[int][]int{}},
		ext:           map[string]any{},
	}
	if l.isLibrary() {
		it.contentTypeID = "0x0101" + strings.ToUpper(strings.ReplaceAll(l.id, "-", ""))
	}
	if author != nil {
		it.authorID, it.editorID = author.id, author.id
	}
	l.nextID++
	for k, v := range values {
		it.values[k] = v
	}
	if _, ok := it.values["Title"]; !ok {
		it.values["Title"] = nil
	}
	l.items = append(l.items, it)
	l.modified = now
	return it
}

func (l *list) removeItem(it *item) {
	for i, x := range l.items {
		if x == it {
			l.items = append(l.items[:i], l.items[i+1:]...)
			return
		}
	}
}

func (f *folder) serverRelativeURL() string {
	if f.parent == nil {
		return f.web.serverRelativeURL
	}
	return f.parent.serverRelativeURL() + "/" + f.name
}

func (f *folder) ownerList() *list {
	for cur := f; cur != nil; cur = cur.parent {
		if cur.list != nil {
			return cur.list
		}
	}
	return nil
}

func (f *folder) fileByName(name string) *file {
	for _, x := range f.files {
		if strings.EqualFold(x.name, name) {
			return x
		}
	}
	return nil
}

func (f *folder) folderByName(name string) *folder {
	for _, x := range f.folders {
		if strings.EqualFold(x.name, name) {
			return x
		}
	}
	return nil
}

func (f *folder) removeFolder(child *folder) {
	for i, x := range f.folders {
		if x == child {
			f.folders = append(f.folders[:i], f.folders[i+1:]...)
			return
		}
	}
}

func (f *folder) removeFile(child *file) {
	for i, x := range f.files {
		if x == child {
			f.files = append(f.files[:i], f.files[i+1:]...)
			return
		}
	}
}

func (f *file) serverRelativeURL() string { return f.folder.serverRelativeURL() + "/" + f.name }

// folderByURL resolves a folder by server relative (or web relative) URL
func (m *model) folderByURL(w *web, u string) *folder {
	parts := m.relativeParts(w, u)
	if parts == nil {
		return nil
	}
	cur := w.rootFolder
	for _, p := range parts {
		cur = cur.folderByName(p)
		if cur == nil {
			return nil
		}
	}
	return cur
}

// fileByURL resolves a file by server relative (or web relative) URL
func (m *model) fileByURL(w *web, u string) *file {
	parts := m.relativeParts(w, u)
	if len(parts) == 0 {
		return nil
	}
	cur := w.rootFolder
	for _, p := range parts[:len(parts)-1] {
		cur = cur.folderByName(p)
		if cur == nil {
			return nil
		}
	}
	return cur.fileByName(parts[len(parts)-1])
}

// relativeParts converts a URL into path parts relative to the web root
func (m *model) relativeParts(w *web, u string) []string {
	u = strings.TrimSuffix(u, "/")
	webURL := strings.ToLower(w.serverRelativeURL)
	lu := strings.ToLower(u)
	switch {
	case lu == webURL:
		return []string{}
	case strings.HasPrefix(lu, webURL+"/"):
		u = u[len(webURL)+1:]
	case strings.HasPrefix(u, "/"):
		return nil
	}
	var parts []string
	for p := range strings.SplitSeq(u, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

func (m *model) walkFolders(fn func(f *folder) bool) {
	var walk func(f *folder) bool
	walk = func(f *folder) bool {
		if !fn(f) {
			return false
		}
		for _, c := range f.folders {
			if !walk(c) {
				return false
			}
		}
		return true
	}
	for _, w := range m.webs {
		if !walk(w.rootFolder) {
			return
		}
	}
}

func (m *model) folderByID(id string) *folder {
	var res *folder
	m.walkFolders(func(f *folder) bool {
		if strings.EqualFold(f.id, id) {
			res = f
			return false
		}
		return true
	})
	return res
}

func (m *model) fileByID(id string) *file {
	var res *file
	m.walkFolders(func(f *folder) bool {
		for _, x := range f.files {
			if strings.EqualFold(x.id, id) {
				res = x
				return false
			}
		}
		return true
	})
	return res
}

// addFolder creates a sub folder (with a list item when inside a list)
func (m *model) addFolder(parent *folder, name string, author *user) (*folder, error) {
	if name == "" || strings.ContainsAny(name, "\"*:<>?/\\|") {
		return nil, errServer("The file or folder name contains invalid characters.")
	}
	if existing := parent.folderByName(name); existing != nil {
		return existing, nil
	}
	now := time.Now().UTC()
	f := &folder{web: parent.web, id: newGUID(), name: name, parent: parent, created: now, modified: now, bag: map[string]any{}}
	if l := parent.ownerList(); l != nil {
		it := l.newItem(map[string]any{"Title": name}, author)
		it.folder = f
		it.contentTypeID = "0x0120" + strings.ToUpper(strings.ReplaceAll(l.id, "-", ""))
		f.item = it
		m.logChange(1, "Folder", l, it)
	}
	parent.folders = append(parent.folders, f)
	return f, nil
}

// addFile creates or overwrites a file
func (m *model) addFile(parent *folder, name string, content []byte, overwrite bool) (*file, error) {
	if name == "" || strings.ContainsAny(name, "\"*:<>?/\\|") {
		return nil, errServer("The file or folder name contains invalid characters.")
	}
	now := time.Now().UTC()
	if existing := parent.fileByName(name); existing != nil {
		if !overwrite {
			return nil, &spError{status: 400, code: "-2130575257, Microsoft.SharePoint.SPException",
				msg: fmt.Sprintf("A file with the name %s already exists. It was last modified by %s on %s.", existing.serverRelativeURL(), "John Doe", spDate(existing.modified))}
		}
		existing.content = append([]byte(nil), content...)
		existing.modified = now
		existing.minorVersion++
		if existing.item != nil {
			existing.item.modified = now
			existing.item.version++
			m.logChange(2, "File", existing.item.list, existing.item)
		}
		return existing, nil
	}
	f := &file{
		folder:       parent,
		id:           newGUID(),
		name:         name,
		content:      append([]byte(nil), content...),
		created:      now,
		modified:     now,
		checkOutType: 2,
		level:        1,
		majorVersion: 1,
		bag:          map[string]any{},
	}
	if l := parent.ownerList(); l != nil {
		it := l.newItem(map[string]any{"Title": nil}, nil)
		it.file = f
		f.item = it
		if l.boolProp("EnableMinorVersions") {
			f.level, f.majorVersion, f.minorVersion = 2, 0, 1
		}
		m.logChange(1, "File", l, it)
	}
	parent.files = append(parent.files, f)
	return f, nil
}

func (l *list) boolProp(name string) bool {
	_, v, ok := lookupProp(l.extra, name)
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

/* Change log */

// logChange records a change in the change log
func (m *model) logChange(changeType int, objectType string, l *list, it *item) {
	m.changeSeq++
	ch := &change{
		seq:        m.changeSeq,
		changeType: changeType,
		objectType: objectType,
		time:       time.Now().UTC(),
	}
	if l != nil {
		ch.listID = l.id
		ch.webID = l.web.id
	}
	if it != nil {
		ch.itemID = it.id
		ch.uniqueID = it.guid
	}
	ch.token = m.changeToken(ch.seq, ch.time)
	m.changes = append(m.changes, ch)
}

// changeToken builds a change token "1;<scope>;<id>;<ticks>;<seq>"
func (m *model) changeToken(seq int64, t time.Time) string {
	ticks := t.UnixNano()/100 + 621355968000000000
	return fmt.Sprintf("1;2;%s;%d;%d", m.id, ticks, seq)
}

func (m *model) currentChangeToken() string { return m.changeToken(m.changeSeq, time.Now().UTC()) }

/* helpers */

func lastPathPart(p string) string {
	p = strings.TrimSuffix(p, "/")
	return p[strings.LastIndex(p, "/")+1:]
}

func defaultRoleDefs() []*roleDef {
	return []*roleDef{
		{id: 1073741829, name: "Full Control", description: "Has full control.", roleTypeKind: 5, order: 1, high: 2147483647, low: 4294967295},
		{id: 1073741828, name: "Design", description: "Can view, add, update, delete, approve, and customize.", roleTypeKind: 4, order: 32, high: 432, low: 1012866047},
		{id: 1073741830, name: "Edit", description: "Can add, edit and delete lists; can view, add, update and delete list items and documents.", roleTypeKind: 6, order: 48, high: 432, low: 1011030767},
		{id: 1073741827, name: "Contribute", description: "Can view, add, update, and delete list items and documents.", roleTypeKind: 3, order: 64, high: 432, low: 1011028719},
		{id: 1073741826, name: "Read", description: "Can view pages and list items and download documents.", roleTypeKind: 2, order: 128, high: 176, low: 138612833},
		{id: 1073741825, name: "Limited Access", description: "Can view specific lists, document libraries, list items, folders, or documents when given permissions.", roleTypeKind: 1, order: 160, hidden: true, high: 48, low: 134287360},
	}
}
