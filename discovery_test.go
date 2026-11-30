package scim

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestServiceProviderConfig(t *testing.T) {
	r := newTestRouter(&fakeUserProvider{})
	w := doRequest(r, http.MethodGet, "/scim/v2/ServiceProviderConfig", "", nil)

	assertSCIMResponse(t, w, http.StatusOK)
	got := decode[serviceProviderConfig](t, w)
	if len(got.Schemas) != 1 || got.Schemas[0] != SchemaServiceProviderConfig {
		t.Errorf("schemas = %v", got.Schemas)
	}
	if !got.Patch.Supported || !got.Filter.Supported || got.Filter.MaxResults != maxResults {
		t.Errorf("patch = %+v, filter = %+v", got.Patch, got.Filter)
	}
	if got.Bulk.Supported || got.Sort.Supported || got.ETag.Supported || got.ChangePassword.Supported {
		t.Errorf("unsupported features announced: %+v", got)
	}
	if len(got.AuthenticationSchemes) != 1 || got.AuthenticationSchemes[0].Type != "oauthbearertoken" {
		t.Errorf("authenticationSchemes = %+v", got.AuthenticationSchemes)
	}
	if got.Meta.Location != "http://example.com/scim/v2/ServiceProviderConfig" {
		t.Errorf("meta.location = %q", got.Meta.Location)
	}
}

func TestResourceTypes(t *testing.T) {
	r := newTestRouter(&fakeUserProvider{})

	t.Run("list", func(t *testing.T) {
		w := doRequest(r, http.MethodGet, "/scim/v2/ResourceTypes", "", nil)

		assertSCIMResponse(t, w, http.StatusOK)
		got := decode[ListResponse[resourceType]](t, w)
		if got.TotalResults != 1 || len(got.Resources) != 1 {
			t.Fatalf("got %+v", got)
		}
		user := got.Resources[0]
		if user.ID != "User" || user.Endpoint != "/Users" || user.Schema != SchemaCoreUser {
			t.Errorf("resource type = %+v", user)
		}
		if user.Meta.Location != "http://example.com/scim/v2/ResourceTypes/User" {
			t.Errorf("meta.location = %q", user.Meta.Location)
		}
	})

	t.Run("get", func(t *testing.T) {
		w := doRequest(r, http.MethodGet, "/scim/v2/ResourceTypes/User", "", nil)

		assertSCIMResponse(t, w, http.StatusOK)
		if got := decode[resourceType](t, w); got.ID != "User" {
			t.Errorf("id = %q", got.ID)
		}
	})

	t.Run("unknown", func(t *testing.T) {
		w := doRequest(r, http.MethodGet, "/scim/v2/ResourceTypes/Group", "", nil)

		assertSCIMError(t, w, http.StatusNotFound, "")
	})

	t.Run("without user provider", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		NewHandler(Providers{}, testToken).RegisterRoutes(r)
		w := doRequest(r, http.MethodGet, "/scim/v2/ResourceTypes", "", nil)

		assertSCIMResponse(t, w, http.StatusOK)
		if got := decode[ListResponse[resourceType]](t, w); got.TotalResults != 0 || got.Resources == nil {
			t.Errorf("got %+v", got)
		}
	})
}

func TestSchemas(t *testing.T) {
	r := newTestRouter(&fakeUserProvider{})

	t.Run("list", func(t *testing.T) {
		w := doRequest(r, http.MethodGet, "/scim/v2/Schemas", "", nil)

		assertSCIMResponse(t, w, http.StatusOK)
		got := decode[ListResponse[map[string]any]](t, w)
		if got.TotalResults != 1 || got.Resources[0]["id"] != string(SchemaCoreUser) {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("get", func(t *testing.T) {
		w := doRequest(r, http.MethodGet, "/scim/v2/Schemas/"+url.PathEscape(string(SchemaCoreUser)), "", nil)

		assertSCIMResponse(t, w, http.StatusOK)
		got := decode[map[string]any](t, w)
		meta, _ := got["meta"].(map[string]any)
		if meta["location"] != "http://example.com/scim/v2/Schemas/"+string(SchemaCoreUser) {
			t.Errorf("meta = %v", got["meta"])
		}
	})

	t.Run("unknown", func(t *testing.T) {
		w := doRequest(r, http.MethodGet, "/scim/v2/Schemas/urn:example:2.0:Thing", "", nil)

		assertSCIMError(t, w, http.StatusNotFound, "")
	})
}

func TestDiscoveryRejects(t *testing.T) {
	r := newTestRouter(&fakeUserProvider{})

	for _, path := range []string{"/scim/v2/ResourceTypes", "/scim/v2/Schemas"} {
		t.Run("filter on "+path, func(t *testing.T) {
			w := doRequest(r, http.MethodGet, path+"?filter="+url.QueryEscape(`name eq "User"`), "", nil)

			assertSCIMError(t, w, http.StatusForbidden, "")
		})
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			w := doRequest(r, method, "/scim/v2/ServiceProviderConfig", "{}", nil)

			assertSCIMError(t, w, http.StatusMethodNotAllowed, "")
			if allow := w.Header().Get("Allow"); allow != http.MethodGet {
				t.Errorf("Allow = %q", allow)
			}
		})
	}

	t.Run("requires auth", func(t *testing.T) {
		w := doRequest(r, http.MethodGet, "/scim/v2/Schemas", "", http.Header{"Authorization": {"Bearer wrong"}})

		assertSCIMError(t, w, http.StatusUnauthorized, "")
	})
}

// The embedded schema must describe User: an attribute it announces but
// User lacks would be accepted by clients and dropped by the server.
func TestUserSchemaMatchesUser(t *testing.T) {
	attrs, _ := userSchema["attributes"].([]any)
	announced := map[string]bool{}

	for _, a := range attrs {
		attr := a.(map[string]any)
		name := attr["name"].(string)
		announced[strings.ToLower(name)] = true

		field, err := userAttributes.lookup(name)
		if err != nil {
			t.Errorf("schema attribute %s: %v", name, err)
			continue
		}
		subs, _ := attr["subAttributes"].([]any)
		for _, s := range subs {
			sub := s.(map[string]any)["name"].(string)
			if _, err := field.subAttributes().lookup(sub); err != nil {
				t.Errorf("schema sub-attribute %s.%s: %v", name, sub, err)
			}
		}
	}

	// id, externalId and meta are common attributes (RFC 7643 section 3.1),
	// not part of the User schema.
	for key, attr := range userAttributes {
		switch key {
		case "id", "externalid", "meta", "schemas":
			continue
		}
		if !announced[key] {
			t.Errorf("User field %s is missing from the schema", attr.name)
		}
	}
}
