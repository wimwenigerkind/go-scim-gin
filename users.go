package scim

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	userResourceType = "User"
	userEndpoint     = "/Users"
)

func (h *Handler) registerUserRoutes(g *gin.RouterGroup) {
	if h.providers.Users == nil {
		return
	}
	g.GET("/Users", h.listUsers)
	g.GET("/Users/:id", h.getUser)
	g.POST("/Users", h.createUser)
	g.POST("/Users/.search", h.searchUsers)
	// A search at the root spans all resource types (RFC 7644 section
	// 3.4.3); users are the only one so far.
	g.POST("/.search", h.searchUsers)
	g.PATCH("/Users/:id", h.patchUser)
	g.PUT("/Users/:id", h.replaceUser)
	g.DELETE("/Users/:id", h.deleteUser)
}

func (h *Handler) listUsers(c *gin.Context) {
	proj, ok := userProjection(c, c.Query("attributes"), c.Query("excludedAttributes"))
	if !ok {
		return
	}
	h.respondUserList(c, c.Query("filter"), proj)
}

// searchRequest https://www.rfc-editor.org/rfc/rfc7644#section-3.4.3
type searchRequest struct {
	Schemas            []Schema `json:"schemas"`
	Attributes         []string `json:"attributes"`
	ExcludedAttributes []string `json:"excludedAttributes"`
	Filter             string   `json:"filter"`
}

// https://www.rfc-editor.org/rfc/rfc7644#section-3.4.3
func (h *Handler) searchUsers(c *gin.Context) {
	var req searchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		scimJSON(c, http.StatusBadRequest, scimError("400", err.Error(), ScimTypeInvalidSyntax))
		return
	}
	if !containsSchema(req.Schemas, SchemaSearchRequest) {
		scimJSON(c, http.StatusBadRequest,
			scimError("400", "schemas must contain "+string(SchemaSearchRequest), ScimTypeInvalidSyntax))
		return
	}
	proj, ok := userProjection(c, strings.Join(req.Attributes, ","), strings.Join(req.ExcludedAttributes, ","))
	if !ok {
		return
	}
	h.respondUserList(c, req.Filter, proj)
}

func (h *Handler) respondUserList(c *gin.Context, rawFilter string, proj projection) {
	var filter *Filter
	if rawFilter != "" {
		f, err := parseFilter(rawFilter, SchemaCoreUser)
		if err != nil {
			scimJSON(c, http.StatusBadRequest,
				scimError("400", fmt.Sprintf("invalid filter: %v", err), ScimTypeInvalidFilter))
			return
		}
		filter = &f
	}

	users, err := h.providers.Users.ListUsers(c.Request.Context(), filter)
	if err != nil {
		providerError(c, err, userResourceType)
		return
	}

	if len(users) > maxResults {
		providerError(c, ErrTooMany, userResourceType)
		return
	}

	resources := make([]any, len(users))
	for i := range users {
		h.prepareUserResponse(c, &users[i])
		resource, err := proj.apply(&users[i])
		if err != nil {
			providerError(c, err, userResourceType)
			return
		}
		resources[i] = resource
	}

	scimJSON(c, http.StatusOK, newListResponse(resources))
}

func (h *Handler) getUser(c *gin.Context) {
	proj, ok := userProjection(c, c.Query("attributes"), c.Query("excludedAttributes"))
	if !ok {
		return
	}

	id := c.Param("id")

	user, err := h.providers.Users.GetUser(c.Request.Context(), id)
	if err == nil && user == nil {
		err = errNilResource
	}
	if err != nil {
		providerError(c, err, userResourceType)
		return
	}

	h.writeUser(c, http.StatusOK, proj, user)
}

// bindUser reads the user of a POST or PUT body. id and meta are readOnly
// (RFC 7643 section 3.1), so the client's values are dropped.
func bindUser(c *gin.Context) (User, bool) {
	var user User
	if err := c.ShouldBindJSON(&user); err != nil {
		scimJSON(c, http.StatusBadRequest, scimError("400", err.Error(), ScimTypeInvalidSyntax))
		return User{}, false
	}

	// https://www.rfc-editor.org/rfc/rfc7643#section-4.1.1
	if strings.TrimSpace(user.UserName) == "" {
		scimJSON(c, http.StatusBadRequest, scimError("400", "userName is required", ScimTypeInvalidValue))
		return User{}, false
	}

	if user.CommonAttributes == nil {
		user.CommonAttributes = &CommonAttributes{}
	}
	user.ID = ""
	user.Meta = nil

	user.Schemas = []Schema{SchemaCoreUser}
	return user, true
}

func (h *Handler) createUser(c *gin.Context) {
	proj, ok := userProjection(c, c.Query("attributes"), c.Query("excludedAttributes"))
	if !ok {
		return
	}
	user, ok := bindUser(c)
	if !ok {
		return
	}

	created, err := h.providers.Users.CreateUser(c.Request.Context(), user)
	if err == nil && created == nil {
		err = errNilResource
	}
	if err != nil {
		providerError(c, err, userResourceType)
		return
	}

	h.prepareUserResponse(c, created)
	c.Header("Location", created.Meta.Location)
	h.writeUser(c, http.StatusCreated, proj, created)
}

func (h *Handler) patchUser(c *gin.Context) {
	proj, ok := userProjection(c, c.Query("attributes"), c.Query("excludedAttributes"))
	if !ok {
		return
	}

	var req patchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		scimJSON(c, http.StatusBadRequest, scimError("400", err.Error(), ScimTypeInvalidSyntax))
		return
	}

	ops, perr := parsePatchRequest(req, SchemaCoreUser)
	if perr != nil {
		scimJSON(c, http.StatusBadRequest, scimError("400", perr.msg, perr.scimType))
		return
	}

	user, err := h.providers.Users.PatchUser(c.Request.Context(), c.Param("id"), ops)
	if err == nil && user == nil {
		err = errNilResource
	}
	if err != nil {
		providerError(c, err, userResourceType)
		return
	}

	// https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2: 200 with the
	// whole resource.
	h.writeUser(c, http.StatusOK, proj, user)
}

func (h *Handler) prepareUserResponse(c *gin.Context, user *User) {
	// https://www.rfc-editor.org/rfc/rfc7643#section-4.1.1: password has
	// "returned" set to "never", whatever the provider hands back.
	user.Password = ""
	// https://www.rfc-editor.org/rfc/rfc7643#section-3: schemas MUST be a
	// non-empty array; providers rarely store it.
	if len(user.Schemas) == 0 {
		user.Schemas = []Schema{SchemaCoreUser}
	}
	if user.CommonAttributes == nil {
		user.CommonAttributes = &CommonAttributes{}
	}
	if user.Meta == nil {
		user.Meta = &Meta{}
	}
	setMeta(user.Meta, userResourceType, h.resourceURL(c, userEndpoint+"/"+user.ID))
}

// https://www.rfc-editor.org/rfc/rfc7644#section-3.5.1
func (h *Handler) replaceUser(c *gin.Context) {
	proj, ok := userProjection(c, c.Query("attributes"), c.Query("excludedAttributes"))
	if !ok {
		return
	}
	user, ok := bindUser(c)
	if !ok {
		return
	}

	replaced, err := h.providers.Users.ReplaceUser(c.Request.Context(), c.Param("id"), user)
	if err == nil && replaced == nil {
		err = errNilResource
	}
	if err != nil {
		providerError(c, err, userResourceType)
		return
	}

	h.writeUser(c, http.StatusOK, proj, replaced)
}

// https://www.rfc-editor.org/rfc/rfc7644#section-3.6
func (h *Handler) deleteUser(c *gin.Context) {
	if err := h.providers.Users.DeleteUser(c.Request.Context(), c.Param("id")); err != nil {
		providerError(c, err, userResourceType)
		return
	}
	c.Status(http.StatusNoContent)
}

// userProjection answers a request that sends both attributes and
// excludedAttributes with 400.
func userProjection(c *gin.Context, attributes, excludedAttributes string) (projection, bool) {
	proj, ok := parseProjection(attributes, excludedAttributes, SchemaCoreUser)
	if !ok {
		scimJSON(c, http.StatusBadRequest,
			scimError("400", "attributes and excludedAttributes are mutually exclusive", ScimTypeInvalidSyntax))
	}
	return proj, ok
}

// writeUser answers with user, limited to the attributes the client asked
// for (RFC 7644 section 3.9).
func (h *Handler) writeUser(c *gin.Context, status int, proj projection, user *User) {
	h.prepareUserResponse(c, user)
	body, err := proj.apply(user)
	if err != nil {
		providerError(c, err, userResourceType)
		return
	}
	scimJSON(c, status, body)
}
