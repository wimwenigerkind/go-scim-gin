package scim

import (
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"testing"
)

func TestProjection(t *testing.T) {
	alice := User{
		CommonAttributes: &CommonAttributes{ID: "1", ExternalID: "ext-1"},
		UserName:         "alice",
		DisplayName:      "Alice",
		Name:             &Name{GivenName: "Alice", FamilyName: "Smith"},
		Emails: []MultiValuedAttributes{
			{Type: "work", Value: "alice@work.example", Primary: true},
			{Type: "home", Value: "alice@home.example"},
		},
	}

	tests := []struct {
		name  string
		query string
		want  map[string]any
	}{
		{"attributes", "attributes=userName", map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1", "userName": "alice",
		}},
		{"attributes are case insensitive and trimmed", "attributes=" + url.QueryEscape(" USERNAME , displayname"), map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1", "userName": "alice", "displayName": "Alice",
		}},
		{"fully qualified attribute", "attributes=" + url.QueryEscape(string(SchemaCoreUser)+":userName"), map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1", "userName": "alice",
		}},
		{"sub-attribute of a complex attribute", "attributes=name.givenName", map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1", "name": map[string]any{"givenName": "Alice"},
		}},
		{"sub-attribute of a multi-valued attribute", "attributes=emails.value", map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1",
			"emails": []any{map[string]any{"value": "alice@work.example"}, map[string]any{"value": "alice@home.example"}},
		}},
		{"whole attribute wins over its sub-attribute", "attributes=" + url.QueryEscape("name,name.givenName"), map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1", "name": map[string]any{"givenName": "Alice", "familyName": "Smith"},
		}},
		{"id cannot be excluded", "excludedAttributes=" + url.QueryEscape("id,schemas,userName,displayName,name,emails,externalId,meta"), map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1",
		}},
		{"excluded sub-attribute", "excludedAttributes=" + url.QueryEscape("emails.type,emails.primary,name,meta,externalId,displayName"), map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1", "userName": "alice",
			"emails": []any{map[string]any{"value": "alice@work.example"}, map[string]any{"value": "alice@home.example"}},
		}},
		{"extension attributes are skipped", "attributes=" + url.QueryEscape("urn:example:2.0:User:x,userName"), map[string]any{
			"schemas": []any{string(SchemaCoreUser)}, "id": "1", "userName": "alice",
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestRouter(&fakeUserProvider{users: []User{alice}})

			w := doRequest(r, http.MethodGet, "/scim/v2/Users/1?"+tt.query, "", nil)
			assertSCIMResponse(t, w, http.StatusOK)
			if got := decode[map[string]any](t, w); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("get:  got %v\n      want %v", got, tt.want)
			}

			w = doRequest(r, http.MethodGet, "/scim/v2/Users?"+tt.query, "", nil)
			assertSCIMResponse(t, w, http.StatusOK)
			list := decode[ListResponse[map[string]any]](t, w)
			if len(list.Resources) != 1 || !reflect.DeepEqual(list.Resources[0], tt.want) {
				t.Errorf("list: got %v\n      want %v", list.Resources, tt.want)
			}
		})
	}

	t.Run("without parameters the response is unchanged", func(t *testing.T) {
		r := newTestRouter(&fakeUserProvider{users: []User{alice}})
		got := decode[map[string]any](t, doRequest(r, http.MethodGet, "/scim/v2/Users/1", "", nil))

		keys := make([]string, 0, len(got))
		for k := range got {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		want := []string{"displayName", "emails", "externalId", "id", "meta", "name", "schemas", "userName"}
		if !slices.Equal(keys, want) {
			t.Errorf("keys = %v, want %v", keys, want)
		}
	})

	t.Run("both parameters", func(t *testing.T) {
		provider := &fakeUserProvider{createdID: "2"}
		r := newTestRouter(provider)
		w := doRequest(r, http.MethodPost, "/scim/v2/Users?attributes=userName&excludedAttributes=name", `{"userName":"bob"}`, nil)

		assertSCIMError(t, w, http.StatusBadRequest, ScimTypeInvalidSyntax)
		if provider.gotCreate != nil {
			t.Error("provider was called despite the invalid query")
		}
	})

	writes := []struct {
		method string
		target string
		body   string
		status int
	}{
		{http.MethodPost, "/scim/v2/Users", `{"userName":"bob","displayName":"Bob"}`, http.StatusCreated},
		{http.MethodPut, "/scim/v2/Users/1", `{"userName":"bob","displayName":"Bob"}`, http.StatusOK},
		{http.MethodPatch, "/scim/v2/Users/1", `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"title","value":"CTO"}]}`, http.StatusOK},
	}
	for _, tt := range writes {
		t.Run(tt.method+" applies attributes", func(t *testing.T) {
			r := newTestRouter(&fakeUserProvider{users: []User{alice}, createdID: "1"})
			w := doRequest(r, tt.method, tt.target+"?attributes=userName", tt.body, nil)

			assertSCIMResponse(t, w, tt.status)
			got := decode[map[string]any](t, w)
			if len(got) != 3 || got["id"] != "1" || got["userName"] == nil || got["schemas"] == nil {
				t.Errorf("got %v", got)
			}
		})
	}

	t.Run("POST keeps the Location header", func(t *testing.T) {
		r := newTestRouter(&fakeUserProvider{createdID: "2"})
		w := doRequest(r, http.MethodPost, "/scim/v2/Users?attributes=userName", `{"userName":"bob"}`, nil)

		if loc := w.Header().Get("Location"); loc != "http://example.com/scim/v2/Users/2" {
			t.Errorf("Location = %q", loc)
		}
	})
}

func TestSearchUsers(t *testing.T) {
	alice := User{CommonAttributes: &CommonAttributes{ID: "1"}, UserName: "alice", DisplayName: "Alice"}
	search := `"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"]`

	t.Run("filter and attributes from the body", func(t *testing.T) {
		provider := &fakeUserProvider{users: []User{alice}}
		body := `{` + search + `,"attributes":["userName"],"filter":"userName eq \"alice\""}`
		w := doRequest(newTestRouter(provider), http.MethodPost, "/scim/v2/Users/.search", body, nil)

		assertSCIMResponse(t, w, http.StatusOK)
		want := &Filter{Field: "userName", Operator: FilterOperatorEqual, Value: "alice", ValueType: FilterValueString}
		if !reflect.DeepEqual(provider.gotFilter, want) {
			t.Errorf("filter = %+v", provider.gotFilter)
		}
		list := decode[ListResponse[map[string]any]](t, w)
		if len(list.Resources) != 1 || len(list.Resources[0]) != 3 || list.Resources[0]["userName"] != "alice" {
			t.Errorf("resources = %v", list.Resources)
		}
	})

	t.Run("at the root", func(t *testing.T) {
		body := `{` + search + `,"attributes":["userName"]}`
		w := doRequest(newTestRouter(&fakeUserProvider{users: []User{alice}}), http.MethodPost, "/scim/v2/.search", body, nil)

		assertSCIMResponse(t, w, http.StatusOK)
		if list := decode[ListResponse[map[string]any]](t, w); list.TotalResults != 1 {
			t.Errorf("got %+v", list)
		}
	})

	t.Run("excludedAttributes from the body", func(t *testing.T) {
		body := `{` + search + `,"excludedAttributes":["displayName","meta"]}`
		w := doRequest(newTestRouter(&fakeUserProvider{users: []User{alice}}), http.MethodPost, "/scim/v2/Users/.search", body, nil)

		assertSCIMResponse(t, w, http.StatusOK)
		list := decode[ListResponse[map[string]any]](t, w)
		if len(list.Resources) != 1 || list.Resources[0]["displayName"] != nil || list.Resources[0]["userName"] != "alice" {
			t.Errorf("resources = %v", list.Resources)
		}
	})

	tests := []struct {
		name     string
		body     string
		scimType ScimType
	}{
		{"invalid json", `{"schemas":`, ScimTypeInvalidSyntax},
		{"missing SearchRequest schema", `{"schemas":[],"filter":"userName pr"}`, ScimTypeInvalidSyntax},
		{"both attribute lists", `{` + search + `,"attributes":["userName"],"excludedAttributes":["name"]}`, ScimTypeInvalidSyntax},
		{"invalid filter", `{` + search + `,"filter":"userName eq"}`, ScimTypeInvalidFilter},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := &fakeUserProvider{users: []User{alice}}
			w := doRequest(newTestRouter(provider), http.MethodPost, "/scim/v2/Users/.search", tt.body, nil)

			assertSCIMError(t, w, http.StatusBadRequest, tt.scimType)
			if provider.listCalled {
				t.Error("provider was called despite the invalid request")
			}
		})
	}
}
