package scim

import (
	_ "embed"
	"encoding/json"
	"maps"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	// SchemaServiceProviderConfig https://www.rfc-editor.org/rfc/rfc7643#section-5
	SchemaServiceProviderConfig Schema = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"

	// SchemaResourceType https://www.rfc-editor.org/rfc/rfc7643#section-6
	SchemaResourceType Schema = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
)

// maxResults is the most users a list returns. Without pagination a larger
// result is answered with tooMany, as ServiceProviderConfig announces.
const maxResults = 1000

// userSchemaJSON is the core User schema of RFC 7643 section 8.7.1, limited to
// the attributes User has.
//
//go:embed schemas/user.json
var userSchemaJSON []byte

var userSchema = mustDecodeObject(userSchemaJSON)

func mustDecodeObject(raw []byte) map[string]any {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		panic(err)
	}
	return obj
}

// https://www.rfc-editor.org/rfc/rfc7643#section-5
type serviceProviderConfig struct {
	Schemas               []Schema               `json:"schemas"`
	Patch                 supported              `json:"patch"`
	Bulk                  bulkConfig             `json:"bulk"`
	Filter                filterConfig           `json:"filter"`
	ChangePassword        supported              `json:"changePassword"`
	Sort                  supported              `json:"sort"`
	ETag                  supported              `json:"etag"`
	AuthenticationSchemes []authenticationScheme `json:"authenticationSchemes"`
	Meta                  Meta                   `json:"meta"`
}

type supported struct {
	Supported bool `json:"supported"`
}

type bulkConfig struct {
	Supported      bool `json:"supported"`
	MaxOperations  int  `json:"maxOperations"`
	MaxPayloadSize int  `json:"maxPayloadSize"`
}

type filterConfig struct {
	Supported  bool `json:"supported"`
	MaxResults int  `json:"maxResults"`
}

type authenticationScheme struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Primary     bool   `json:"primary"`
}

// https://www.rfc-editor.org/rfc/rfc7643#section-6
type resourceType struct {
	Schemas     []Schema `json:"schemas"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Endpoint    string   `json:"endpoint"`
	Description string   `json:"description"`
	Schema      Schema   `json:"schema"`
	Meta        Meta     `json:"meta"`
}

// https://www.rfc-editor.org/rfc/rfc7644#section-4
func (h *Handler) registerDiscoveryRoutes(g *gin.RouterGroup) {
	g.GET("/ServiceProviderConfig", h.getServiceProviderConfig)
	g.GET("/ResourceTypes", h.listResourceTypes)
	g.GET("/ResourceTypes/:id", h.getResourceType)
	g.GET("/Schemas", h.listSchemas)
	g.GET("/Schemas/:id", h.getSchema)

	for _, path := range []string{"/ServiceProviderConfig", "/ResourceTypes", "/ResourceTypes/:id", "/Schemas", "/Schemas/:id"} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			g.Handle(method, path, methodNotAllowed)
		}
	}
}

func (h *Handler) getServiceProviderConfig(c *gin.Context) {
	scimJSON(c, http.StatusOK, serviceProviderConfig{
		Schemas:        []Schema{SchemaServiceProviderConfig},
		Patch:          supported{Supported: true},
		Filter:         filterConfig{Supported: true, MaxResults: maxResults},
		ChangePassword: supported{},
		Sort:           supported{},
		ETag:           supported{},
		AuthenticationSchemes: []authenticationScheme{{
			Type:        "oauthbearertoken",
			Name:        "OAuth Bearer Token",
			Description: "Authentication with a static bearer token in the Authorization header",
			Primary:     true,
		}},
		Meta: Meta{
			ResourceType: "ServiceProviderConfig",
			Location:     h.resourceURL(c, "/ServiceProviderConfig"),
		},
	})
}

func (h *Handler) resourceTypes(c *gin.Context) []resourceType {
	var types []resourceType
	if h.providers.Users != nil {
		types = append(types, resourceType{
			Schemas:     []Schema{SchemaResourceType},
			ID:          userResourceType,
			Name:        userResourceType,
			Endpoint:    userEndpoint,
			Description: "User Account",
			Schema:      SchemaCoreUser,
			Meta: Meta{
				ResourceType: "ResourceType",
				Location:     h.resourceURL(c, "/ResourceTypes/"+userResourceType),
			},
		})
	}
	return types
}

func (h *Handler) schemas(c *gin.Context) []map[string]any {
	var schemas []map[string]any
	if h.providers.Users != nil {
		schema := maps.Clone(userSchema)
		schema["meta"] = Meta{
			ResourceType: "Schema",
			Location:     h.resourceURL(c, "/Schemas/"+string(SchemaCoreUser)),
		}
		schemas = append(schemas, schema)
	}
	return schemas
}

func (h *Handler) listResourceTypes(c *gin.Context) {
	if rejectFilter(c) {
		return
	}
	scimJSON(c, http.StatusOK, newListResponse(h.resourceTypes(c)))
}

func (h *Handler) getResourceType(c *gin.Context) {
	for _, t := range h.resourceTypes(c) {
		if strings.EqualFold(t.ID, c.Param("id")) {
			scimJSON(c, http.StatusOK, t)
			return
		}
	}
	scimJSON(c, http.StatusNotFound, scimError("404", "ResourceType not found"))
}

func (h *Handler) listSchemas(c *gin.Context) {
	if rejectFilter(c) {
		return
	}
	scimJSON(c, http.StatusOK, newListResponse(h.schemas(c)))
}

func (h *Handler) getSchema(c *gin.Context) {
	for _, s := range h.schemas(c) {
		if id, _ := s["id"].(string); strings.EqualFold(id, c.Param("id")) {
			scimJSON(c, http.StatusOK, s)
			return
		}
	}
	scimJSON(c, http.StatusNotFound, scimError("404", "Schema not found"))
}

// rejectFilter answers a filter on a discovery endpoint with 403, as
// RFC 7644 section 4 recommends.
func rejectFilter(c *gin.Context) bool {
	if c.Query("filter") == "" {
		return false
	}
	scimJSON(c, http.StatusForbidden, scimError("403", "Filtering is not supported on this endpoint"))
	return true
}

func methodNotAllowed(c *gin.Context) {
	c.Header("Allow", http.MethodGet)
	scimJSON(c, http.StatusMethodNotAllowed, scimError("405", c.Request.Method+" is not allowed"))
}
