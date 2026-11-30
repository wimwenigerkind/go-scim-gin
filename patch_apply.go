package scim

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// ApplyPatch applies the operations a PatchUser call receives to user, for
// providers that load the user, change it and store it as a whole. It
// applies all of them or none: on error user is unchanged, and the error
// wraps ErrInvalidPath, ErrInvalidValue or ErrNoTarget, so a provider can
// return it as it is.
//
// Attributes of other schemas than the core User schema are rejected with
// ErrInvalidPath, since User has no field to hold them.
func ApplyPatch(user *User, ops []PatchOperation) error {
	raw, err := json.Marshal(user)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := decodeJSON(raw, &doc); err != nil {
		return err
	}

	for i, op := range ops {
		if err := applyPatchOperation(doc, op); err != nil {
			return fmt.Errorf("operation %d: %w", i, err)
		}
	}

	raw, err = json.Marshal(doc)
	if err != nil {
		return err
	}
	var patched User
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&patched); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return fmt.Errorf("%s cannot be a %s: %w", typeErr.Field, typeErr.Value, ErrInvalidValue)
		}
		return fmt.Errorf("%v: %w", err, ErrInvalidValue)
	}
	if strings.TrimSpace(patched.UserName) == "" {
		return fmt.Errorf("userName is required: %w", ErrInvalidValue)
	}
	*user = patched
	return nil
}

// https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2
func applyPatchOperation(doc map[string]any, op PatchOperation) error {
	path := op.Path
	if path.Schema != "" {
		return fmt.Errorf("schema %s is not supported: %w", path.Schema, ErrInvalidPath)
	}
	attr, err := userAttributes.lookup(path.Attribute)
	if err != nil {
		return err
	}
	if path.Filter != nil && !attr.multiValued() {
		return fmt.Errorf("%s is not multi-valued: %w", attr.name, ErrInvalidPath)
	}

	var subAttr attribute
	if path.SubAttribute != "" {
		subs := attr.subAttributes()
		if subs == nil {
			return fmt.Errorf("%s has no sub-attributes: %w", attr.name, ErrInvalidPath)
		}
		if subAttr, err = subs.lookup(path.SubAttribute); err != nil {
			return err
		}
	}

	var value any
	if len(op.Value) > 0 {
		if err := decodeJSON(op.Value, &value); err != nil {
			return fmt.Errorf("%v: %w", err, ErrInvalidValue)
		}
	}

	switch {
	case path.Filter != nil:
		return applyToMatches(doc, op.Op, attr, path.Filter, subAttr.name, value)
	case path.SubAttribute != "":
		return applyToSubAttribute(doc, op.Op, attr, subAttr.name, value)
	default:
		return applyToAttribute(doc, op.Op, attr, value)
	}
}

func applyToAttribute(doc map[string]any, op PatchOp, attr attribute, value any) error {
	if op == PatchOpRemove {
		// Entra ID without aadOptscim062020 names the values to remove in
		// value instead of in a path filter.
		if value != nil && attr.multiValued() {
			doc[attr.name] = withoutValues(asSlice(doc[attr.name]), asSlice(value))
			return nil
		}
		delete(doc, attr.name)
		return nil
	}

	switch {
	case attr.multiValued():
		items, err := attr.canonicalItems(asSlice(value))
		if err != nil {
			return err
		}
		if op == PatchOpReplace {
			doc[attr.name] = items
			return nil
		}
		existing := asSlice(doc[attr.name])
		for _, item := range items {
			if !containsValue(existing, item) {
				existing = append(existing, item)
			}
		}
		doc[attr.name] = existing
	case attr.subAttributes() != nil:
		// Add and replace both merge into a complex attribute: sub-attributes
		// missing from value are left unchanged (RFC 7644 section 3.5.2.3).
		obj, err := attr.canonicalObject(value)
		if err != nil {
			return err
		}
		target, _ := doc[attr.name].(map[string]any)
		if target == nil {
			target = map[string]any{}
		}
		for k, v := range obj {
			target[k] = v
		}
		doc[attr.name] = target
	default:
		doc[attr.name] = value
	}
	return nil
}

func applyToSubAttribute(doc map[string]any, op PatchOp, attr attribute, sub string, value any) error {
	if !attr.multiValued() {
		target, _ := doc[attr.name].(map[string]any)
		if op == PatchOpRemove {
			delete(target, sub)
			return nil
		}
		if target == nil {
			target = map[string]any{}
			doc[attr.name] = target
		}
		target[sub] = value
		return nil
	}

	// "emails.type" without a filter targets the sub-attribute of every value.
	items := asSlice(doc[attr.name])
	if len(items) == 0 && op != PatchOpRemove {
		return fmt.Errorf("%s has no values: %w", attr.name, ErrNoTarget)
	}
	for _, item := range items {
		if obj, ok := item.(map[string]any); ok {
			setOrDelete(obj, op, sub, value)
		}
	}
	return nil
}

func applyToMatches(doc map[string]any, op PatchOp, attr attribute, filter *Filter, sub string, value any) error {
	subs := attr.subAttributes()
	if subs == nil {
		return fmt.Errorf("%s has no sub-attributes to filter on: %w", attr.name, ErrInvalidPath)
	}
	field, err := subs.lookup(filter.Field)
	if err != nil {
		return err
	}

	items := asSlice(doc[attr.name])
	var matched []int
	for i, item := range items {
		if obj, ok := item.(map[string]any); ok && matchesFilter(obj, field, filter) {
			matched = append(matched, i)
		}
	}

	if len(matched) == 0 {
		if op == PatchOpRemove {
			return fmt.Errorf("no value of %s matches the filter: %w", attr.name, ErrNoTarget)
		}
		// RFC 7644 section 3.5.2.3 asks for noTarget here, but Entra ID
		// replaces emails[type eq "work"].value on users that have no work
		// email yet and expects the value to be created.
		item, err := newFilteredItem(attr, field, filter, sub, value)
		if err != nil {
			return err
		}
		doc[attr.name] = append(items, item)
		return nil
	}

	if op == PatchOpRemove && sub == "" {
		kept := make([]any, 0, len(items)-len(matched))
		for i, item := range items {
			if !containsIndex(matched, i) {
				kept = append(kept, item)
			}
		}
		doc[attr.name] = kept
		return nil
	}

	for _, i := range matched {
		obj := items[i].(map[string]any)
		if sub != "" {
			setOrDelete(obj, op, sub, value)
			continue
		}
		replacement, err := subs.canonicalObject(attr.name, value)
		if err != nil {
			return err
		}
		if op == PatchOpReplace {
			items[i] = replacement
			continue
		}
		for k, v := range replacement {
			obj[k] = v
		}
	}
	doc[attr.name] = items
	return nil
}

// newFilteredItem builds the value an add or replace creates when its filter
// matches nothing. Only an eq filter says what the new value looks like.
func newFilteredItem(attr attribute, field attribute, filter *Filter, sub string, value any) (map[string]any, error) {
	if filter.Operator != FilterOperatorEqual || filter.ValueType == FilterValueNull {
		return nil, fmt.Errorf("no value of %s matches the filter: %w", attr.name, ErrNoTarget)
	}
	item := map[string]any{}
	if sub == "" {
		obj, err := attr.subAttributes().canonicalObject(attr.name, value)
		if err != nil {
			return nil, err
		}
		item = obj
	} else {
		item[sub] = value
	}
	var literal any
	if err := decodeJSON([]byte(filterLiteral(filter)), &literal); err != nil {
		return nil, err
	}
	item[field.name] = literal
	return item, nil
}

func filterLiteral(f *Filter) string {
	if f.ValueType == FilterValueString {
		b, _ := json.Marshal(f.Value)
		return string(b)
	}
	return f.Value
}

// matchesFilter evaluates a value filter against one value of a
// multi-valued attribute. Strings compare case-insensitively, since the
// sub-attributes of the core multi-valued attributes are not caseExact.
func matchesFilter(obj map[string]any, field attribute, f *Filter) bool {
	got, present := obj[field.name]
	if got == nil {
		present = false
	}
	// A false boolean is omitted when the user is marshalled.
	if !present && field.typ.Kind() == reflect.Bool {
		got, present = false, true
	}

	switch f.Operator {
	case FilterOperatorPresent:
		return present && got != ""
	case FilterOperatorNotEqual:
		if !present {
			return f.ValueType != FilterValueNull
		}
	}
	if f.ValueType == FilterValueNull {
		return (f.Operator == FilterOperatorEqual) != present
	}
	if !present {
		return false
	}

	switch f.ValueType {
	case FilterValueBoolean:
		b, ok := got.(bool)
		equal := ok && fmt.Sprint(b) == f.Value
		return equal == (f.Operator == FilterOperatorEqual)
	case FilterValueString:
		s, ok := got.(string)
		if !ok {
			return false
		}
		have, want := strings.ToLower(s), strings.ToLower(f.Value)
		switch f.Operator {
		case FilterOperatorContains:
			return strings.Contains(have, want)
		case FilterOperatorStartsWith:
			return strings.HasPrefix(have, want)
		case FilterOperatorEndsWith:
			return strings.HasSuffix(have, want)
		}
		return compare(f.Operator, strings.Compare(have, want))
	}
	// The multi-valued attributes of User have no numeric sub-attributes.
	return false
}

func compare(op FilterOperator, c int) bool {
	switch op {
	case FilterOperatorEqual:
		return c == 0
	case FilterOperatorNotEqual:
		return c != 0
	case FilterOperatorGreaterThan:
		return c > 0
	case FilterOperatorGreaterThanOrEqual:
		return c >= 0
	case FilterOperatorLessThan:
		return c < 0
	case FilterOperatorLessThanOrEqual:
		return c <= 0
	}
	return false
}

func setOrDelete(obj map[string]any, op PatchOp, key string, value any) {
	if op == PatchOpRemove {
		delete(obj, key)
		return
	}
	obj[key] = value
}

// withoutValues drops the items whose value sub-attribute matches that of
// one of remove, which may be objects ({"value": "x"}) or plain values.
func withoutValues(items, remove []any) []any {
	kept := make([]any, 0, len(items))
	for _, item := range items {
		if !containsValueOf(remove, valueOf(item)) {
			kept = append(kept, item)
		}
	}
	return kept
}

func containsValueOf(items []any, value any) bool {
	for _, item := range items {
		if reflect.DeepEqual(valueOf(item), value) {
			return true
		}
	}
	return false
}

func valueOf(item any) any {
	if obj, ok := item.(map[string]any); ok {
		for k, v := range obj {
			if strings.EqualFold(k, "value") {
				return v
			}
		}
		return nil
	}
	return item
}

func containsValue(items []any, value any) bool {
	for _, item := range items {
		if reflect.DeepEqual(item, value) {
			return true
		}
	}
	return false
}

func containsIndex(indices []int, i int) bool {
	for _, j := range indices {
		if j == i {
			return true
		}
	}
	return false
}

func asSlice(v any) []any {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		return v
	}
	return []any{v}
}

// decodeJSON keeps numbers as json.Number, so that they survive the round
// trip through a generic value unchanged.
func decodeJSON(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
}

// attribute describes a field of a resource type by its JSON name, which
// ApplyPatch writes so that a client's spelling ("NickName") cannot leave
// two keys for one field.
type attribute struct {
	name string
	typ  reflect.Type
}

// attributes is keyed by the lowercased JSON name: attribute names are case
// insensitive (RFC 7643 section 2.1).
type attributes map[string]attribute

var userAttributes = attributesOf(reflect.TypeFor[User]())

func attributesOf(t reflect.Type) attributes {
	attrs := attributes{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			for k, v := range attributesOf(derefType(f.Type)) {
				attrs[k] = v
			}
			continue
		}
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		attrs[strings.ToLower(name)] = attribute{name: name, typ: derefType(f.Type)}
	}
	return attrs
}

func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func (a attributes) lookup(name string) (attribute, error) {
	attr, ok := a[strings.ToLower(name)]
	if !ok {
		return attribute{}, fmt.Errorf("unknown attribute %q: %w", name, ErrInvalidPath)
	}
	return attr, nil
}

// canonicalObject renames the keys of a complex value to their JSON names.
func (a attributes) canonicalObject(owner string, value any) (map[string]any, error) {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("value of %s must be an object: %w", owner, ErrInvalidValue)
	}
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		attr, err := a.lookup(k)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", owner, err)
		}
		out[attr.name] = v
	}
	return out, nil
}

func (a attribute) multiValued() bool {
	return a.typ.Kind() == reflect.Slice
}

// subAttributes returns nil for an attribute without sub-attributes.
func (a attribute) subAttributes() attributes {
	t := a.typ
	if t.Kind() == reflect.Slice {
		t = derefType(t.Elem())
	}
	if t.Kind() != reflect.Struct || t == reflect.TypeFor[time.Time]() {
		return nil
	}
	return attributesOf(t)
}

func (a attribute) canonicalObject(value any) (map[string]any, error) {
	return a.subAttributes().canonicalObject(a.name, value)
}

func (a attribute) canonicalItems(items []any) ([]any, error) {
	subs := a.subAttributes()
	if subs == nil {
		return items, nil
	}
	out := make([]any, len(items))
	for i, item := range items {
		obj, err := subs.canonicalObject(a.name, item)
		if err != nil {
			return nil, err
		}
		out[i] = obj
	}
	return out, nil
}
