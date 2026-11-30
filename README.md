# go-scim-gin

A SCIM v2.0 implementation for Go using [Gin](https://github.com/gin-gonic/gin),
implementing [RFC 7643](https://www.rfc-editor.org/rfc/rfc7643) (Schema) and
[RFC 7644](https://www.rfc-editor.org/rfc/rfc7644) (Protocol).

> **Status:** Work in progress.

## Features

### Users

- [x] `GET    /scim/v2/Users` list ([RFC 7644 §3.4.2](https://www.rfc-editor.org/rfc/rfc7644#section-3.4.2))
- [x] `GET    /scim/v2/Users/:id` read ([RFC 7644 §3.4.1](https://www.rfc-editor.org/rfc/rfc7644#section-3.4.1))
- [x] `POST   /scim/v2/Users/.search` and `/scim/v2/.search` search ([RFC 7644 §3.4.3](https://www.rfc-editor.org/rfc/rfc7644#section-3.4.3))
- [x] `POST   /scim/v2/Users` create ([RFC 7644 §3.3](https://www.rfc-editor.org/rfc/rfc7644#section-3.3))
- [x] `PUT    /scim/v2/Users/:id` replace ([RFC 7644 §3.5.1](https://www.rfc-editor.org/rfc/rfc7644#section-3.5.1))
- [x] `PATCH  /scim/v2/Users/:id` partial update ([RFC 7644 §3.5.2](https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2))
- [x] `DELETE /scim/v2/Users/:id` delete ([RFC 7644 §3.6](https://www.rfc-editor.org/rfc/rfc7644#section-3.6))

### Protocol

- [x] Bearer-token authentication ([RFC 7644 §2](https://www.rfc-editor.org/rfc/rfc7644#section-2))
- [x] `application/scim+json` content type ([RFC 7644 §3.1](https://www.rfc-editor.org/rfc/rfc7644#section-3.1))
- [x] Server-controlled `meta` ([RFC 7643 §3.1](https://www.rfc-editor.org/rfc/rfc7643#section-3.1))
- [x] `Location` header on create ([RFC 7644 §3.3](https://www.rfc-editor.org/rfc/rfc7644#section-3.3))
- [x] SCIM error responses ([RFC 7644 §3.12](https://www.rfc-editor.org/rfc/rfc7644#section-3.12))
- [x] `WWW-Authenticate` on 401 ([RFC 7235 §4.1](https://www.rfc-editor.org/rfc/rfc7235#section-4.1))
- [x] Filter single `attr op value` and `attr pr` ([RFC 7644 §3.4.2.2](https://www.rfc-editor.org/rfc/rfc7644#section-3.4.2.2))
- [x] `attributes` and `excludedAttributes` ([RFC 7644 §3.9](https://www.rfc-editor.org/rfc/rfc7644#section-3.9))
- [x] `/ServiceProviderConfig`, `/ResourceTypes` and `/Schemas` ([RFC 7644 §4](https://www.rfc-editor.org/rfc/rfc7644#section-4))
- [ ] Compound filters (`and`, `or`, `not`, value paths)
- [ ] Pagination and sorting

## Usage

```go
import scim "github.com/wimwenigerkind/go-scim-gin"

provider := &MyProvider{} // implements scim.UserProvider
handler := scim.NewHandler(scim.Providers{Users: provider}, "test-token")

r := gin.Default()
handler.RegisterRoutes(r)
r.Run(":8080")
```

`RegisterRoutes` takes any `gin.IRouter`, so the routes can live below a group.
`Location` and `meta.location` include the group's prefix:

```go
handler.RegisterRoutes(r.Group("/api")) // serves /api/scim/v2/Users
```

Behind a reverse proxy that rewrites the host or the path, set the externally
visible base URL:

```go
handler := scim.NewHandler(providers, token,
	scim.WithBaseURL("https://portal.example.com/api/scim/v2"))
```

### PATCH

`PatchUser` receives validated operations, each with a parsed path. A provider
that stores the user as a whole can apply them with `scim.ApplyPatch`:

```go
func (p *MyProvider) PatchUser(ctx context.Context, id string, ops []scim.PatchOperation) (*scim.User, error) {
	user, err := p.GetUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := scim.ApplyPatch(user, ops); err != nil {
		return nil, err
	}
	return user, p.save(ctx, user)
}
```

An add or replace whose value filter matches nothing creates the value, as
Entra ID expects for `emails[type eq "work"].value`.

### Provider errors

Return these from a provider, wrapped or not, to get the matching response.
The messages of the `invalidFilter`, `invalidValue`, `invalidPath` and
`noTarget` errors are returned to the client, so wrap them with what the
client got wrong, not with a database error. Any other error becomes a 500;
its text goes to `c.Errors` for your logging middleware, not to the client.

| Error                       | Response                 |
|-----------------------------|--------------------------|
| `scim.ErrNotFound`          | 404                      |
| `scim.ErrConflict`          | 409 `uniqueness`         |
| `scim.ErrTooMany`           | 400 `tooMany`            |
| `scim.ErrUnsupportedFilter` | 400 `invalidFilter`      |
| `scim.ErrInvalidValue`      | 400 `invalidValue`       |
| `scim.ErrInvalidPath`       | 400 `invalidPath`        |
| `scim.ErrNoTarget`          | 400 `noTarget`           |

## License

Licensed under the [MIT License](LICENSE).
