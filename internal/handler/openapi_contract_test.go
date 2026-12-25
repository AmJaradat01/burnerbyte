package handler

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/storage"
	"github.com/amjaradat01/burnerbyte/internal/webhook"
)

// The path/method check in docs/openapi_sync_test.go cannot see a body that
// no longer matches the Go type the handler decodes. That is how 1.26.0
// shipped request bodies the server rejected or silently ignored (an SSO
// provider's default_team_id, the org settings PATCH, the team settings
// update, the admin user PATCH). This test pins the documented component
// schemas to the Go types: every documented property must be a JSON field
// of the type with a compatible JSON type, and every JSON field of the type
// must be documented (minus the fields listed as not part of the body).
//
// When you change a request or response type below, update its schema in
// docs/openapi.json (and web/src/types); the web side checks its request
// builders against the same schemas (web/src/lib/openapi-contract.test.ts).

type schemaContract struct {
	schema string
	typ    reflect.Type
	// JSON fields of typ that are not part of the documented object, such
	// as server-assigned fields of a type that doubles as a response.
	notInSchema []string
}

var schemaContracts = []schemaContract{
	{schema: "WebhookEventPayload", typ: reflect.TypeOf(webhook.EventPayload{})},
	{schema: "OutboxCounts", typ: reflect.TypeOf(postgres.OutboxCounts{})},
	{schema: "QueryTimeoutError", typ: reflect.TypeOf(middleware.QueryTimeoutError{})},
	{schema: "OutboxEvent", typ: reflect.TypeOf(postgres.OutboxEvent{})},
	{schema: "OutboxDeadEvent", typ: reflect.TypeOf(postgres.OutboxDeadEvent{})},
	{schema: "UserListCounts", typ: reflect.TypeOf(postgres.UserListCounts{})},
	{schema: "APIKeySummary", typ: reflect.TypeOf(postgres.APIKeySummary{})},
	{schema: "WebhookSummary", typ: reflect.TypeOf(postgres.WebhookSummary{})},
	{schema: "SSOProviderInput", typ: reflect.TypeOf(ssoProviderRequest{}),
		notInSchema: []string{"id", "linked_user_count", "created_at", "updated_at"}},
	{schema: "OrgSettingsUpdate", typ: reflect.TypeOf(domain.OrgSettings{})},
	{schema: "UpdateOrgInput", typ: reflect.TypeOf(domain.UpdateOrgInput{})},
	{schema: "UpdateTeamInput", typ: reflect.TypeOf(domain.UpdateTeamInput{})},
	{schema: "TeamSettingsUpdate", typ: reflect.TypeOf(domain.TeamSettings{})},
	{schema: "AdminUserUpdate", typ: reflect.TypeOf(adminUserUpdateRequest{})},
	// The member-list join fields are never set on the caller's own row.
	{schema: "MyMembership", typ: reflect.TypeOf(domain.MyOrgMembership{}),
		notInSchema: []string{"email", "display_name", "last_login_at"}},
	{schema: "Webhook", typ: reflect.TypeOf(domain.Webhook{})},
	{schema: "CreateWebhookInput", typ: reflect.TypeOf(domain.CreateWebhookInput{})},
	{schema: "UpdateWebhookInput", typ: reflect.TypeOf(domain.UpdateWebhookInput{})},
	{schema: "RotateWebhookSecretInput", typ: reflect.TypeOf(domain.RotateWebhookSecretInput{})},
	{schema: "InviteMemberInput", typ: reflect.TypeOf(domain.InviteMemberInput{})},
	{schema: "BulkInviteMemberInput", typ: reflect.TypeOf(domain.BulkInviteMemberInput{})},
	{schema: "BulkInviteResult", typ: reflect.TypeOf(domain.BulkInviteResult{})},
	{schema: "InviteTeamAssignment", typ: reflect.TypeOf(domain.InviteTeamAssign{})},
	{schema: "EmailSummary", typ: reflect.TypeOf(domain.EmailSummary{})},
	{schema: "BulkRequest", typ: reflect.TypeOf(domain.BulkRequest{})},
	{schema: "BulkItemResult", typ: reflect.TypeOf(domain.BulkItemResult{})},
	{schema: "BulkResult", typ: reflect.TypeOf(domain.BulkResult{})},
	{schema: "BulkAssignRequest", typ: reflect.TypeOf(domain.BulkAssignRequest{})},
	{schema: "ActivityRange", typ: reflect.TypeOf(domain.ActivityRange{})},
	{schema: "StorageProviderConfig", typ: reflect.TypeOf(storage.ProviderConfig{})},
	{schema: "StorageProviderSecret", typ: reflect.TypeOf(storage.ProviderSecret{})},
	{schema: "StorageProviderInput", typ: reflect.TypeOf(service.StorageProviderInput{})},
	{schema: "StorageProviderTestInput", typ: reflect.TypeOf(storageProviderTestRequest{})},
	{schema: "PlatformOwnerCandidate", typ: reflect.TypeOf(postgres.OwnerCandidate{})},
	{schema: "StorageProviderCreateInput", typ: reflect.TypeOf(storageProviderCreateRequest{})},
	{schema: "StorageProviderUpdateInput", typ: reflect.TypeOf(storageProviderUpdateRequest{})},
	{schema: "StorageConfirmInput", typ: reflect.TypeOf(storageConfirmRequest{})},
	{schema: "PlatformOwnerTransferInput", typ: reflect.TypeOf(ownerTransferRequest{})},
	{schema: "StorageProvider", typ: reflect.TypeOf(service.StorageProviderView{})},
	{schema: "StorageUsage", typ: reflect.TypeOf(postgres.ProviderUsage{})},
	{schema: "StorageProbeResult", typ: reflect.TypeOf(storage.ProbeResult{})},
	{schema: "StorageProbeStep", typ: reflect.TypeOf(storage.ProbeStep{})},
	{schema: "StorageKind", typ: reflect.TypeOf(storage.KindInfo{})},
	{schema: "StoredFile", typ: reflect.TypeOf(postgres.InventoryEntry{})},
	{schema: "StoredFileMove", typ: reflect.TypeOf(postgres.InventoryMove{})},
	{schema: "StoredFileTotals", typ: reflect.TypeOf(postgres.InventoryTotals{})},
	{schema: "StoredFileFilter", typ: reflect.TypeOf(service.StoredFileFilter{})},
	{schema: "StorageMigration", typ: reflect.TypeOf(postgres.MigrationJob{})},
	{schema: "StorageMigrationFilterSnapshot", typ: reflect.TypeOf(postgres.InventoryFilter{})},
	{schema: "StorageMigrationSelection", typ: reflect.TypeOf(postgres.MigrationSelection{})},
	{schema: "StorageMigrationStats", typ: reflect.TypeOf(postgres.MigrationStats{})},
	{schema: "StorageMigrationProgress", typ: reflect.TypeOf(service.MigrationProgress{})},
	{schema: "StorageMigrationItem", typ: reflect.TypeOf(postgres.MigrationItem{})},
	{schema: "StorageMigrationCreateInput", typ: reflect.TypeOf(migrationCreateRequest{})},
	{schema: "StorageMigrationSelectionInput", typ: reflect.TypeOf(service.MigrationSelectionInput{})},
	{schema: "StorageSourceDeletionInput", typ: reflect.TypeOf(service.SourceDeletionInput{})},
	{schema: "StorageMigrationControlInput", typ: reflect.TypeOf(migrationControlRequest{})},
	{schema: "PlatformOwner", typ: reflect.TypeOf(postgres.PlatformOwner{})},
	{schema: "SetupStorageInput", typ: reflect.TypeOf(setupStorageInput{})},
}

type oaSchema struct {
	Ref                  string               `json:"$ref"`
	Type                 string               `json:"type"`
	Format               string               `json:"format"`
	Nullable             bool                 `json:"nullable"`
	Properties           map[string]*oaSchema `json:"properties"`
	Items                *oaSchema            `json:"items"`
	AdditionalProperties json.RawMessage      `json:"additionalProperties"`
}

type jsonField struct {
	name string
	typ  reflect.Type
}

// jsonFields lists the fields encoding/json reads and writes for t, with
// embedded structs flattened and the shallower field winning, as
// encoding/json does.
func jsonFields(t reflect.Type) map[string]jsonField {
	out := map[string]jsonField{}
	var walk func(t reflect.Type, depth int, depths map[string]int)
	walk = func(t reflect.Type, depth int, depths map[string]int) {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if f.Anonymous && name == "" {
				ft := f.Type
				if ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct {
					walk(ft, depth+1, depths)
					continue
				}
			}
			if !f.IsExported() {
				continue
			}
			if name == "" {
				name = f.Name
			}
			if d, seen := depths[name]; seen && d <= depth {
				continue
			}
			depths[name] = depth
			out[name] = jsonField{name: name, typ: f.Type}
		}
	}
	walk(t, 0, map[string]int{})
	return out
}

var (
	rawMessageType = reflect.TypeOf(json.RawMessage(nil))
	uuidType       = reflect.TypeOf(uuid.UUID{})
	timeType       = reflect.TypeOf(time.Time{})
)

// reporter is the part of testing.T the checker uses, so the self-test can
// record findings without failing.
type reporter interface {
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
}

type findings struct{ n int }

func (f *findings) Errorf(string, ...any) { f.n++ }
func (f *findings) Fatalf(string, ...any) { f.n++ }

type contractChecker struct {
	t       reporter
	schemas map[string]*oaSchema
}

func (c *contractChecker) resolve(s *oaSchema) *oaSchema {
	for s != nil && s.Ref != "" {
		name := strings.TrimPrefix(s.Ref, "#/components/schemas/")
		next, ok := c.schemas[name]
		if !ok {
			c.t.Fatalf("unresolved $ref %s", s.Ref)
		}
		s = next
	}
	return s
}

// checkValue compares one documented value with the Go type that carries it.
func (c *contractChecker) checkValue(path string, s *oaSchema, t reflect.Type) {
	s = c.resolve(s)
	if t == rawMessageType {
		// Decoded by hand (absent vs null); any documented type is fine.
		return
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	} else if s.Nullable && t.Kind() != reflect.Slice && t.Kind() != reflect.Map && t.Kind() != reflect.Interface {
		c.t.Errorf("%s: documented as nullable, but %s cannot tell null from a value", path, t)
	}
	switch t {
	case uuidType:
		c.want(path, s, "string", t)
		if s.Format != "uuid" {
			c.t.Errorf("%s: %s should be documented with format uuid", path, t)
		}
		return
	case timeType:
		c.want(path, s, "string", t)
		return
	}
	switch t.Kind() {
	case reflect.String:
		c.want(path, s, "string", t)
	case reflect.Bool:
		c.want(path, s, "boolean", t)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		c.want(path, s, "integer", t)
	case reflect.Float32, reflect.Float64:
		if s.Type != "number" && s.Type != "integer" {
			c.t.Errorf("%s: documented as %q, Go type %s is a number", path, s.Type, t)
		}
	case reflect.Slice, reflect.Array:
		c.want(path, s, "array", t)
		if s.Items == nil {
			c.t.Errorf("%s: array without items", path)
			return
		}
		c.checkValue(path+"[]", s.Items, t.Elem())
	case reflect.Map, reflect.Interface:
		// Free-form; nothing more to compare.
	case reflect.Struct:
		c.want(path, s, "object", t)
		c.checkObject(path, s, t, nil)
	default:
		c.t.Errorf("%s: unsupported Go type %s", path, t)
	}
}

func (c *contractChecker) want(path string, s *oaSchema, typ string, t reflect.Type) {
	if s.Type != typ {
		c.t.Errorf("%s: documented as %q, but the Go type %s is a JSON %s", path, s.Type, t, typ)
	}
}

func (c *contractChecker) checkObject(path string, s *oaSchema, t reflect.Type, notInSchema []string) {
	s = c.resolve(s)
	fields := jsonFields(t)
	skip := map[string]bool{}
	for _, n := range notInSchema {
		if _, ok := fields[n]; !ok {
			c.t.Errorf("%s: %q is listed as not documented but is not a JSON field of %s", path, n, t)
		}
		skip[n] = true
	}
	names := make([]string, 0, len(s.Properties))
	for n := range s.Properties {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f, ok := fields[n]
		if !ok {
			c.t.Errorf("%s.%s: documented, but %s has no such JSON field (the server ignores it)", path, n, t)
			continue
		}
		if skip[n] {
			c.t.Errorf("%s.%s: documented, but listed as not part of the schema", path, n)
		}
		c.checkValue(path+"."+n, s.Properties[n], f.typ)
	}
	for n := range fields {
		if _, ok := s.Properties[n]; !ok && !skip[n] {
			c.t.Errorf("%s: JSON field %q of %s is not documented", path, n, t)
		}
	}
}

func loadComponentSchemas(t *testing.T) map[string]*oaSchema {
	t.Helper()
	data, err := docsFS.ReadFile("docs/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]*oaSchema `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Components.Schemas
}

func TestOpenAPISchemasMatchGoTypes(t *testing.T) {
	schemas := loadComponentSchemas(t)
	c := &contractChecker{t: t, schemas: schemas}
	for _, sc := range schemaContracts {
		s, ok := schemas[sc.schema]
		if !ok {
			t.Errorf("components.schemas.%s is missing from openapi.json", sc.schema)
			continue
		}
		c.checkObject(sc.schema, s, sc.typ, sc.notInSchema)
	}
}

// The checker itself must catch the kinds of drift it exists for.
func TestOpenAPIContractCheckerCatchesDrift(t *testing.T) {
	type body struct {
		Name    string     `json:"name"`
		TeamID  *uuid.UUID `json:"team_id,omitempty"`
		Enabled bool       `json:"enabled"`
	}
	cases := map[string]*oaSchema{
		"renamed field": {Type: "object", Properties: map[string]*oaSchema{
			"name": {Type: "string"}, "default_team": {Type: "string", Format: "uuid"}, "enabled": {Type: "boolean"}}},
		"wrong type": {Type: "object", Properties: map[string]*oaSchema{
			"name": {Type: "string"}, "team_id": {Type: "string", Format: "uuid"}, "enabled": {Type: "string"}}},
		"undocumented field": {Type: "object", Properties: map[string]*oaSchema{
			"name": {Type: "string"}, "enabled": {Type: "boolean"}}},
		"nullable without pointer": {Type: "object", Properties: map[string]*oaSchema{
			"name": {Type: "string", Nullable: true}, "team_id": {Type: "string", Format: "uuid"}, "enabled": {Type: "boolean"}}},
	}
	for name, s := range cases {
		inner := &findings{}
		c := &contractChecker{t: inner, schemas: map[string]*oaSchema{}}
		c.checkObject(name, s, reflect.TypeOf(body{}), nil)
		if inner.n == 0 {
			t.Errorf("%s: not detected", name)
		}
	}
	ok := &oaSchema{Type: "object", Properties: map[string]*oaSchema{
		"name": {Type: "string"}, "team_id": {Type: "string", Format: "uuid", Nullable: true}, "enabled": {Type: "boolean"}}}
	inner := &findings{}
	(&contractChecker{t: inner}).checkObject("ok", ok, reflect.TypeOf(body{}), nil)
	if inner.n != 0 {
		t.Error("a matching schema was reported as drift")
	}
}
