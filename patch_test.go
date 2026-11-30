package scim

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestParsePatchPath(t *testing.T) {
	work := &Filter{Field: "type", Operator: FilterOperatorEqual, Value: "work", ValueType: FilterValueString}

	tests := []struct {
		name    string
		path    string
		want    *PatchPath
		wantErr string
	}{
		{"attribute", "displayName", &PatchPath{Attribute: "displayName"}, ""},
		{"sub-attribute", "name.givenName", &PatchPath{Attribute: "name", SubAttribute: "givenName"}, ""},
		{"value filter", `emails[type eq "work"]`, &PatchPath{Attribute: "emails", Filter: work}, ""},
		{"value filter with sub-attribute", `emails[type eq "work"].value`, &PatchPath{Attribute: "emails", Filter: work, SubAttribute: "value"}, ""},
		{"bracket inside filter string", `emails[value eq "a]b"]`, &PatchPath{
			Attribute: "emails",
			Filter:    &Filter{Field: "value", Operator: FilterOperatorEqual, Value: "a]b", ValueType: FilterValueString},
		}, ""},
		{"core schema urn is stripped", "urn:ietf:params:scim:schemas:core:2.0:User:name.familyName", &PatchPath{Attribute: "name", SubAttribute: "familyName"}, ""},
		{"extension schema is kept", "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department", &PatchPath{
			Schema:    "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User",
			Attribute: "department",
		}, ""},
		{"extension with value filter", `urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:manager[value eq "a:b"]`, &PatchPath{
			Schema:    "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User",
			Attribute: "manager",
			Filter:    &Filter{Field: "value", Operator: FilterOperatorEqual, Value: "a:b", ValueType: FilterValueString},
		}, ""},
		{"schema urn without attribute", "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User", nil, "names a schema, not an attribute"},
		{"own schema urn without attribute", "urn:ietf:params:scim:schemas:core:2.0:User", nil, "names a schema, not an attribute"},
		{"version-like value in filter is not a schema", `urn:example:2.0:User:emails[value eq "x:1.0:y"]`, &PatchPath{
			Schema:    "urn:example:2.0:User",
			Attribute: "emails",
			Filter:    &Filter{Field: "value", Operator: FilterOperatorEqual, Value: "x:1.0:y", ValueType: FilterValueString},
		}, ""},
		{"missing closing bracket", `emails[type eq "work"`, nil, "missing ]"},
		{"invalid filter", `emails[type eq]`, nil, "expected pr or an operator"},
		{"junk after bracket", `emails[type eq "work"]value`, nil, `unexpected "value" after ]`},
		{"trailing dot", "name.", nil, "missing sub-attribute"},
		{"attribute starting with digit", "1name", nil, `invalid attribute name "1name"`},
		{"invalid sub-attribute", "name.given.name", nil, `invalid sub-attribute name "given.name"`},
		{"empty attribute before filter", `[type eq "work"]`, nil, `invalid attribute name ""`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePatchPath(tt.path, SchemaCoreUser)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parsePatchPath(%q) error = %v, want error containing %q", tt.path, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parsePatchPath(%q) unexpected error: %v", tt.path, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parsePatchPath(%q) = %+v, want %+v", tt.path, got, tt.want)
			}
		})
	}
}

func TestParsePatchRequest(t *testing.T) {
	const patchOp = `"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"]`
	const enterprise Schema = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"

	tests := []struct {
		name         string
		body         string
		want         []PatchOperation
		wantScimType ScimType
		wantErr      string
	}{
		{
			name: "op is case-insensitive",
			body: `{` + patchOp + `,"Operations":[{"op":"Add","path":"title","value":"Boss"}]}`,
			want: []PatchOperation{{Op: PatchOpAdd, Path: &PatchPath{Attribute: "title"}, Value: json.RawMessage(`"Boss"`)}},
		},
		{
			name: "replace without path is split per attribute",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","value":{"displayName":"Bjfe","active":false}}]}`,
			want: []PatchOperation{
				{Op: PatchOpReplace, Path: &PatchPath{Attribute: "displayName"}, Value: json.RawMessage(`"Bjfe"`)},
				{Op: PatchOpReplace, Path: &PatchPath{Attribute: "active"}, Value: json.RawMessage(`false`)},
			},
		},
		{
			// The request Microsoft documents for aadOptscim062020.
			name: "entra keys written as paths",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","value":{
				"name.givenName":"Kkom",
				"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:employeeNumber":"Aklq"
			}}]}`,
			want: []PatchOperation{
				{Op: PatchOpReplace, Path: &PatchPath{Attribute: "name", SubAttribute: "givenName"}, Value: json.RawMessage(`"Kkom"`)},
				{Op: PatchOpReplace, Path: &PatchPath{Schema: enterprise, Attribute: "employeeNumber"}, Value: json.RawMessage(`"Aklq"`)},
			},
		},
		{
			name: "rfc form nests complex attributes and extensions",
			body: `{` + patchOp + `,"Operations":[{"op":"add","value":{
				"name":{"givenName":"Kkom"},
				"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":{"employeeNumber":"Aklq","department":"IT"}
			}}]}`,
			want: []PatchOperation{
				{Op: PatchOpAdd, Path: &PatchPath{Attribute: "name"}, Value: json.RawMessage(`{"givenName":"Kkom"}`)},
				{Op: PatchOpAdd, Path: &PatchPath{Schema: enterprise, Attribute: "employeeNumber"}, Value: json.RawMessage(`"Aklq"`)},
				{Op: PatchOpAdd, Path: &PatchPath{Schema: enterprise, Attribute: "department"}, Value: json.RawMessage(`"IT"`)},
			},
		},
		{
			name: "core schema urn as key is unwrapped",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","value":{"urn:ietf:params:scim:schemas:core:2.0:User":{"title":"Boss"}}}]}`,
			want: []PatchOperation{{Op: PatchOpReplace, Path: &PatchPath{Attribute: "title"}, Value: json.RawMessage(`"Boss"`)}},
		},
		{
			name: "null attribute in a value object becomes remove",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","value":{"nickName":null}}]}`,
			want: []PatchOperation{{Op: PatchOpRemove, Path: &PatchPath{Attribute: "nickName"}}},
		},
		{
			// Entra ID without aadOptscim062020 names the members to remove
			// in value; dropping it would remove all members.
			name: "remove keeps its value",
			body: `{` + patchOp + `,"Operations":[{"op":"Remove","path":"members","value":[{"value":"u1091"}]}]}`,
			want: []PatchOperation{{Op: PatchOpRemove, Path: &PatchPath{Attribute: "members"}, Value: json.RawMessage(`[{"value":"u1091"}]`)}},
		},
		{
			name: "entra boolean string for active",
			body: `{` + patchOp + `,"Operations":[{"op":"Replace","path":"active","value":"False"}]}`,
			want: []PatchOperation{{Op: PatchOpReplace, Path: &PatchPath{Attribute: "active"}, Value: json.RawMessage(`false`)}},
		},
		{
			name: "boolean string inside a value object",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","value":{"active":"True"}}]}`,
			want: []PatchOperation{{Op: PatchOpReplace, Path: &PatchPath{Attribute: "active"}, Value: json.RawMessage(`true`)}},
		},
		{
			name: "boolean string for primary",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","path":"emails[type eq \"work\"].primary","value":"true"}]}`,
			want: []PatchOperation{{
				Op: PatchOpReplace,
				Path: &PatchPath{
					Attribute:    "emails",
					Filter:       &Filter{Field: "type", Operator: FilterOperatorEqual, Value: "work", ValueType: FilterValueString},
					SubAttribute: "primary",
				},
				Value: json.RawMessage(`true`),
			}},
		},
		{
			name: "primary inside a list value",
			body: `{` + patchOp + `,"Operations":[{"op":"add","path":"roles","value":[{"value":"admin","Primary":"True"}]}]}`,
			want: []PatchOperation{{Op: PatchOpAdd, Path: &PatchPath{Attribute: "roles"}, Value: json.RawMessage(`[{"Primary":true,"value":"admin"}]`)}},
		},
		{
			name: "primary inside a filtered value",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","path":"emails[type eq \"work\"]","value":{"value":"a@x","primary":"false"}}]}`,
			want: []PatchOperation{{
				Op: PatchOpReplace,
				Path: &PatchPath{
					Attribute: "emails",
					Filter:    &Filter{Field: "type", Operator: FilterOperatorEqual, Value: "work", ValueType: FilterValueString},
				},
				Value: json.RawMessage(`{"primary":false,"value":"a@x"}`),
			}},
		},
		{
			name: "value without primary strings is kept as sent",
			body: `{` + patchOp + `,"Operations":[{"op":"add","path":"roles","value":[{"value":"admin", "primary":true}]}]}`,
			want: []PatchOperation{{Op: PatchOpAdd, Path: &PatchPath{Attribute: "roles"}, Value: json.RawMessage(`[{"value":"admin", "primary":true}]`)}},
		},
		{
			name: "string False is kept for a string attribute",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","path":"nickName","value":"False"}]}`,
			want: []PatchOperation{{Op: PatchOpReplace, Path: &PatchPath{Attribute: "nickName"}, Value: json.RawMessage(`"False"`)}},
		},
		{
			name: "other strings are kept for active",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","path":"active","value":"yes"}]}`,
			want: []PatchOperation{{Op: PatchOpReplace, Path: &PatchPath{Attribute: "active"}, Value: json.RawMessage(`"yes"`)}},
		},
		{
			name:         "empty value object",
			body:         `{` + patchOp + `,"Operations":[{"op":"replace","value":{}}]}`,
			wantScimType: ScimTypeInvalidSyntax,
			wantErr:      "requires at least one attribute",
		},
		{
			name:         "extension key without an object",
			body:         `{` + patchOp + `,"Operations":[{"op":"replace","value":{"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":"x"}}]}`,
			wantScimType: ScimTypeInvalidSyntax,
			wantErr:      "must be an object",
		},
		{
			name:         "read-only attribute inside a value object",
			body:         `{` + patchOp + `,"Operations":[{"op":"replace","value":{"id":"2"}}]}`,
			wantScimType: ScimTypeMutability,
			wantErr:      "id is read-only",
		},
		{
			name: "schema urn is case-insensitive",
			body: `{"schemas":["URN:ietf:params:scim:api:messages:2.0:patchop"],"Operations":[{"op":"remove","path":"title"}]}`,
			want: []PatchOperation{{Op: PatchOpRemove, Path: &PatchPath{Attribute: "title"}}},
		},
		{
			name:         "missing schema",
			body:         `{"Operations":[{"op":"remove","path":"title"}]}`,
			wantScimType: ScimTypeInvalidSyntax,
			wantErr:      "schemas must contain",
		},
		{
			name:         "no operations",
			body:         `{` + patchOp + `,"Operations":[]}`,
			wantScimType: ScimTypeInvalidSyntax,
			wantErr:      "at least one operation",
		},
		{
			name:         "unknown op",
			body:         `{` + patchOp + `,"Operations":[{"op":"move","path":"title"}]}`,
			wantScimType: ScimTypeInvalidSyntax,
			wantErr:      `operation 0: unknown op "move"`,
		},
		{
			name:         "add without value",
			body:         `{` + patchOp + `,"Operations":[{"op":"add","path":"title"}]}`,
			wantScimType: ScimTypeInvalidSyntax,
			wantErr:      "operation 0: add requires a value",
		},
		{
			name:         "replace with null value",
			body:         `{` + patchOp + `,"Operations":[{"op":"replace","path":"title","value":null}]}`,
			wantScimType: ScimTypeInvalidSyntax,
			wantErr:      "operation 0: replace requires a value",
		},
		{
			name:         "add without path needs an object",
			body:         `{` + patchOp + `,"Operations":[{"op":"add","value":"x"}]}`,
			wantScimType: ScimTypeInvalidSyntax,
			wantErr:      "requires an object value",
		},
		{
			name:         "remove without path",
			body:         `{` + patchOp + `,"Operations":[{"op":"remove"}]}`,
			wantScimType: ScimTypeNoTarget,
			wantErr:      "operation 0: remove requires a path",
		},
		{
			name:         "invalid path",
			body:         `{` + patchOp + `,"Operations":[{"op":"remove","path":"title"},{"op":"remove","path":"1x"}]}`,
			wantScimType: ScimTypeInvalidPath,
			wantErr:      "operation 1: path",
		},
		{
			name:         "meta is read-only",
			body:         `{` + patchOp + `,"Operations":[{"op":"replace","path":"meta.location","value":"x"}]}`,
			wantScimType: ScimTypeMutability,
			wantErr:      "operation 0: meta is read-only",
		},
		{
			name:         "remove required userName",
			body:         `{` + patchOp + `,"Operations":[{"op":"remove","path":"UserName"}]}`,
			wantScimType: ScimTypeMutability,
			wantErr:      "operation 0: UserName is required",
		},
		{
			name:         "userName set to null",
			body:         `{` + patchOp + `,"Operations":[{"op":"replace","value":{"userName":null}}]}`,
			wantScimType: ScimTypeMutability,
			wantErr:      "operation 0: userName is required",
		},
		{
			name: "extension userName is not required",
			body: `{` + patchOp + `,"Operations":[{"op":"remove","path":"urn:example:ext:2.0:User:userName"}]}`,
			want: []PatchOperation{{
				Op:   PatchOpRemove,
				Path: &PatchPath{Schema: "urn:example:ext:2.0:User", Attribute: "userName"},
			}},
		},
		{
			name: "extension id is not the core id",
			body: `{` + patchOp + `,"Operations":[{"op":"replace","path":"urn:example:ext:2.0:User:id","value":"x"}]}`,
			want: []PatchOperation{{
				Op:    PatchOpReplace,
				Path:  &PatchPath{Schema: "urn:example:ext:2.0:User", Attribute: "id"},
				Value: json.RawMessage(`"x"`),
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req patchRequest
			if err := json.Unmarshal([]byte(tt.body), &req); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			got, err := parsePatchRequest(req, SchemaCoreUser)

			if tt.wantErr != "" {
				if err == nil || err.scimType != tt.wantScimType || !strings.Contains(err.msg, tt.wantErr) {
					t.Fatalf("error = %+v, want %s error containing %q", err, tt.wantScimType, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %+v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
