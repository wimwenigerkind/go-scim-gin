package scim

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func testAlice() *User {
	return &User{
		CommonAttributes: &CommonAttributes{ID: "1", Meta: &Meta{ResourceType: "User"}},
		Schemas:          []Schema{SchemaCoreUser},
		UserName:         "alice",
		Name:             &Name{GivenName: "Alice", FamilyName: "Smith"},
		Active:           new(true),
		Emails: []MultiValuedAttributes{
			{Type: "work", Value: "alice@work.example", Primary: true},
			{Type: "home", Value: "alice@home.example"},
		},
	}
}

// patchOps parses operations the way the PATCH endpoint does.
func patchOps(t *testing.T, operations string) []PatchOperation {
	t.Helper()
	var req patchRequest
	body := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":` + operations + `}`
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("invalid test body: %v", err)
	}
	ops, perr := parsePatchRequest(req, SchemaCoreUser)
	if perr != nil {
		t.Fatalf("parsePatchRequest: %s", perr.msg)
	}
	return ops
}

func TestApplyPatch(t *testing.T) {
	tests := []struct {
		name       string
		operations string
		want       func(u *User)
	}{
		{"replace attribute", `[{"op":"replace","path":"displayName","value":"Al"}]`, func(u *User) {
			u.DisplayName = "Al"
		}},
		{"attribute names are case insensitive", `[{"op":"Replace","path":"DisplayName","value":"Al"}]`, func(u *User) {
			u.DisplayName = "Al"
		}},
		{"Entra boolean string", `[{"op":"Replace","path":"active","value":"False"}]`, func(u *User) {
			u.Active = new(false)
		}},
		{"remove attribute", `[{"op":"remove","path":"active"}]`, func(u *User) {
			u.Active = nil
		}},
		{"remove missing attribute is a no-op", `[{"op":"remove","path":"nickName"}]`, func(*User) {}},
		{"replace sub-attribute", `[{"op":"replace","path":"name.givenName","value":"Ali"}]`, func(u *User) {
			u.Name.GivenName = "Ali"
		}},
		{"replace complex attribute merges", `[{"op":"replace","path":"name","value":{"GivenName":"Ali"}}]`, func(u *User) {
			u.Name.GivenName = "Ali"
		}},
		{"remove sub-attribute", `[{"op":"remove","path":"name.familyName"}]`, func(u *User) {
			u.Name.FamilyName = ""
		}},
		{"Entra path-less replace", `[{"op":"replace","value":{"name.givenName":"Ali","active":false,"title":"CTO"}}]`, func(u *User) {
			u.Name.GivenName = "Ali"
			u.Active = new(false)
			u.Title = "CTO"
		}},
		{"operations apply in order", `[{"op":"replace","value":{"name":{"givenName":"A"},"name.givenName":"B"}}]`, func(u *User) {
			u.Name.GivenName = "B"
		}},
		{"add to multi-valued attribute appends", `[{"op":"add","path":"emails","value":[{"type":"other","value":"a@other.example"}]}]`, func(u *User) {
			u.Emails = append(u.Emails, MultiValuedAttributes{Type: "other", Value: "a@other.example"})
		}},
		{"add to roles", `[{"op":"add","path":"roles","value":[{"value":"admin","primary":"True"}]}]`, func(u *User) {
			u.Roles = []MultiValuedAttributes{{Value: "admin", Primary: true}}
		}},
		{"add an existing value does not duplicate it", `[{"op":"add","path":"emails","value":{"type":"home","value":"alice@home.example"}}]`, func(*User) {}},
		{"replace multi-valued attribute", `[{"op":"replace","path":"emails","value":[{"type":"work","value":"new@work.example"}]}]`, func(u *User) {
			u.Emails = []MultiValuedAttributes{{Type: "work", Value: "new@work.example"}}
		}},
		{"replace filtered sub-attribute", `[{"op":"replace","path":"emails[type eq \"WORK\"].value","value":"new@work.example"}]`, func(u *User) {
			u.Emails[0].Value = "new@work.example"
		}},
		{"replace filtered value", `[{"op":"replace","path":"emails[type eq \"home\"]","value":{"type":"home","value":"new@home.example"}}]`, func(u *User) {
			u.Emails[1].Value = "new@home.example"
		}},
		{"add to filtered value merges", `[{"op":"add","path":"emails[type eq \"home\"]","value":{"display":"Home"}}]`, func(u *User) {
			u.Emails[1].Display = "Home"
		}},
		{"filter without match creates the value", `[{"op":"replace","path":"emails[type eq \"other\"].value","value":"a@other.example"}]`, func(u *User) {
			u.Emails = append(u.Emails, MultiValuedAttributes{Type: "other", Value: "a@other.example"})
		}},
		{"filter without match creates the whole value", `[{"op":"add","path":"emails[type eq \"other\"]","value":{"value":"a@other.example"}}]`, func(u *User) {
			u.Emails = append(u.Emails, MultiValuedAttributes{Type: "other", Value: "a@other.example"})
		}},
		{"boolean filter without match creates the value", `[{"op":"remove","path":"emails[type eq \"work\"].primary"},{"op":"replace","path":"emails[primary eq true].type","value":"work"}]`, func(u *User) {
			u.Emails[0].Primary = false
			u.Emails = append(u.Emails, MultiValuedAttributes{Type: "work", Primary: true})
		}},
		{"remove filtered value", `[{"op":"remove","path":"emails[type eq \"home\"]"}]`, func(u *User) {
			u.Emails = u.Emails[:1]
		}},
		{"remove filtered sub-attribute", `[{"op":"remove","path":"emails[type eq \"work\"].primary"}]`, func(u *User) {
			u.Emails[0].Primary = false
		}},
		{"filter on an omitted false boolean", `[{"op":"remove","path":"emails[primary eq false]"}]`, func(u *User) {
			u.Emails = u.Emails[:1]
		}},
		{"filter with co", `[{"op":"remove","path":"emails[value co \"@home\"]"}]`, func(u *User) {
			u.Emails = u.Emails[:1]
		}},
		{"remove by value as Entra sends it", `[{"op":"Remove","path":"emails","value":[{"value":"alice@home.example"}]}]`, func(u *User) {
			u.Emails = u.Emails[:1]
		}},
		{"sub-attribute of every value", `[{"op":"replace","path":"emails.display","value":"Mail"}]`, func(u *User) {
			u.Emails[0].Display = "Mail"
			u.Emails[1].Display = "Mail"
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := testAlice()
			want := testAlice()
			tt.want(want)

			if err := ApplyPatch(got, patchOps(t, tt.operations)); err != nil {
				t.Fatalf("ApplyPatch: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				gotJSON, _ := json.Marshal(got)
				wantJSON, _ := json.Marshal(want)
				t.Errorf("got  %s\nwant %s", gotJSON, wantJSON)
			}
		})
	}
}

func TestApplyPatchErrors(t *testing.T) {
	tests := []struct {
		name       string
		operations string
		want       error
	}{
		{"unknown attribute", `[{"op":"replace","path":"nickNam","value":"x"}]`, ErrInvalidPath},
		{"extension attribute", `[{"op":"replace","path":"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department","value":"x"}]`, ErrInvalidPath},
		{"sub-attribute of a simple attribute", `[{"op":"replace","path":"displayName.x","value":"x"}]`, ErrInvalidPath},
		{"unknown sub-attribute", `[{"op":"replace","path":"name.nickName","value":"x"}]`, ErrInvalidPath},
		{"unknown key in a complex value", `[{"op":"replace","path":"name","value":{"nick":"x"}}]`, ErrInvalidPath},
		{"filter on a single-valued attribute", `[{"op":"remove","path":"name[givenName eq \"Alice\"]"}]`, ErrInvalidPath},
		{"filter on an unknown field", `[{"op":"remove","path":"emails[kind eq \"work\"]"}]`, ErrInvalidPath},
		{"remove without match", `[{"op":"remove","path":"emails[type eq \"other\"]"}]`, ErrNoTarget},
		{"non-eq filter without match", `[{"op":"replace","path":"emails[type sw \"x\"].value","value":"x"}]`, ErrNoTarget},
		{"null filter without match", `[{"op":"replace","path":"emails[type eq null].value","value":"x"}]`, ErrNoTarget},
		{"sub-attribute of no values", `[{"op":"replace","path":"phoneNumbers.type","value":"work"}]`, ErrNoTarget},
		{"wrong type", `[{"op":"replace","path":"active","value":"yes"}]`, ErrInvalidValue},
		{"complex attribute set to a string", `[{"op":"replace","path":"name","value":"Alice"}]`, ErrInvalidValue},
		{"blank userName", `[{"op":"replace","path":"userName","value":" "}]`, ErrInvalidValue},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := testAlice()
			err := ApplyPatch(got, patchOps(t, tt.operations))
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if !reflect.DeepEqual(got, testAlice()) {
				t.Error("user changed despite the error")
			}
		})
	}

	t.Run("all or none", func(t *testing.T) {
		got := testAlice()
		ops := patchOps(t, `[{"op":"replace","path":"title","value":"CTO"},{"op":"replace","path":"nickNam","value":"x"}]`)
		if err := ApplyPatch(got, ops); err == nil {
			t.Fatal("expected an error")
		}
		if got.Title != "" {
			t.Errorf("first operation was applied: title = %q", got.Title)
		}
	})
}

func TestMatchesFilter(t *testing.T) {
	email := map[string]any{"type": "Work", "value": "alice@work.example"}
	emailFields := userAttributes["emails"].subAttributes()

	tests := []struct {
		filter string
		want   bool
	}{
		{`type eq "work"`, true},
		{`type eq "home"`, false},
		{`type ne "home"`, true},
		{`type ne "work"`, false},
		{`display ne "x"`, true},
		{`value co "@WORK"`, true},
		{`value sw "alice"`, true},
		{`value sw "bob"`, false},
		{`value ew ".example"`, true},
		{`type gt "home"`, true},
		{`type ge "work"`, true},
		{`type lt "home"`, false},
		{`type le "work"`, true},
		{`type pr`, true},
		{`display pr`, false},
		{`display eq null`, true},
		{`type eq null`, false},
		{`display ne null`, false},
		{`type ne null`, true},
		{`display eq "x"`, false},
		{`primary eq false`, true},
		{`primary eq true`, false},
		{`primary ne true`, true},
		{`type eq true`, false},
		{`value eq 5`, false},
	}

	for _, tt := range tests {
		t.Run(tt.filter, func(t *testing.T) {
			tokens, err := tokenize(tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			f, err := parse(tokens)
			if err != nil {
				t.Fatal(err)
			}
			field, err := emailFields.lookup(f.Field)
			if err != nil {
				t.Fatal(err)
			}
			if got := matchesFilter(email, field, &f); got != tt.want {
				t.Errorf("matchesFilter = %v, want %v", got, tt.want)
			}
		})
	}
}
