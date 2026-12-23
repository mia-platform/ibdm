// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strconv"
	"strings"

	"github.com/mia-platform/secret-go/secret"
)

// Categories of the errors ResolveSecrets reports. They replace the text of the underlying error,
// which may name the environment variable or the file that holds the secret.
const (
	categoryFileNotFound     = "file not found"
	categoryPermissionDenied = "permission denied"
	categoryNotRegularFile   = "not a regular file"
	categoryFileTooLarge     = "file too large"
	categoryVariableNotSet   = "variable not set"
	categoryCannotDecode     = "cannot decode"
	categoryKeyNotFound      = "key not found"
	categoryUnreadable       = "unreadable"
)

var (
	errNotPointer         = errors.New("secrets can only be walked through a non-nil pointer")
	errNotAddressable     = errors.New("a secret held by value in an interface cannot be changed: hold a pointer instead")
	errUnexportedEmbedded = errors.New("a secret in an embedded struct of an unexported type cannot be changed: export the type")
	refType               = reflect.TypeFor[secret.Ref]()
)

// SecretVisitor is called by WalkSecrets for every secret that is set, with its JSON path and a
// pointer to it. An error stops the walk.
type SecretVisitor func(path string, ref *secret.Ref) error

// WalkSecrets calls visit for every secret.Ref reachable from v that is set (not IsZero): through
// exported struct fields, pointers, interfaces, slices, arrays and maps. The path given to visit
// is a JSON Pointer (RFC 6901) built from the json tags of the fields, the indexes of the slices and
// the keys of the maps, e.g. "/source/connection/secrets/token". v must be a non-nil pointer, so
// that visit can change the secrets it receives; a secret held in a map is changed through a copy
// that is written back to the map.
func WalkSecrets(v any, visit SecretVisitor) error {
	value := reflect.ValueOf(v)
	if value.Kind() != reflect.Pointer || value.IsNil() {
		return errNotPointer
	}
	return walk(value, "", visit)
}

// ResolveSecrets reads the value of every secret reachable from v that is set, as WalkSecrets
// finds them, removing one trailing newline from file secrets read as a whole. It goes on after a
// failure and returns the failures joined with errors.Join: each one is a FieldError whose message
// is a category such as "file not found" or "variable not set", e.g.
// "/source/connection/secrets/token: file not found". The text of the underlying error is never
// included: it names the variable or the file. Literal secrets are kept as they are.
func ResolveSecrets(v any) error {
	var failures []error
	err := WalkSecrets(v, func(path string, ref *secret.Ref) error {
		if err := ref.Resolve(secret.TrimNewline()); err != nil {
			failures = append(failures, FieldError{Path: path, Message: secretErrorCategory(err)})
		}
		return nil
	})
	if err != nil {
		return err
	}
	return errors.Join(failures...)
}

// LiteralSecretPaths returns the JSON path of every secret reachable from v that is written as a
// plain value in the document instead of a reference to a variable or a file.
func LiteralSecretPaths(v any) ([]string, error) {
	var paths []string
	err := WalkSecrets(v, func(path string, ref *secret.Ref) error {
		if ref.IsLiteral() {
			paths = append(paths, path)
		}
		return nil
	})
	return paths, err
}

// secretErrorCategory names the kind of failure of err without repeating its text.
func secretErrorCategory(err error) string {
	switch {
	case errors.Is(err, secret.ErrNotRegularFile):
		return categoryNotRegularFile
	case errors.Is(err, secret.ErrFileTooLarge):
		return categoryFileTooLarge
	case errors.Is(err, fs.ErrNotExist):
		return categoryFileNotFound
	case errors.Is(err, fs.ErrPermission):
		return categoryPermissionDenied
	case errors.Is(err, secret.ErrInvalidEnv):
		return categoryVariableNotSet
	case errors.Is(err, secret.ErrExtractKeyFailed):
		return categoryKeyNotFound
	case errors.Is(err, secret.ErrDecodeFailed), errors.Is(err, secret.ErrUnsupportedEncoding):
		return categoryCannotDecode
	default:
		return categoryUnreadable
	}
}

// walk visits the secrets reachable from value, whose JSON path is path.
func walk(value reflect.Value, path string, visit SecretVisitor) error {
	if value.Type() == refType {
		return visitRef(value, path, visit)
	}

	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return nil
		}
		return walk(value.Elem(), path, visit)
	case reflect.Interface:
		return walkInterface(value, path, visit)
	case reflect.Struct:
		return walkStruct(value, path, visit)
	case reflect.Slice, reflect.Array:
		for i := range value.Len() {
			if err := walk(value.Index(i), path+"/"+strconv.Itoa(i), visit); err != nil {
				return err
			}
		}
		return nil
	case reflect.Map:
		return walkMap(value, path, visit)
	default:
		return nil
	}
}

// visitRef calls visit for the Ref in value when it is set.
func visitRef(value reflect.Value, path string, visit SecretVisitor) error {
	if !value.CanAddr() {
		return fmt.Errorf("%s: %w", pathLabel(path), errNotAddressable)
	}
	ref, ok := value.Addr().Interface().(*secret.Ref)
	if !ok || ref.IsZero() {
		return nil
	}
	return visit(path, ref)
}

// walkInterface walks the value held by an interface. A pointer is followed; a value is walked
// through a copy that is stored back when the interface can be set.
func walkInterface(value reflect.Value, path string, visit SecretVisitor) error {
	if value.IsNil() {
		return nil
	}
	held := value.Elem()
	if held.Kind() == reflect.Pointer {
		return walk(held, path, visit)
	}
	if !canHoldSecret(held.Type()) {
		return nil
	}
	if !value.CanSet() {
		return fmt.Errorf("%s: %w", pathLabel(path), errNotAddressable)
	}

	copied := reflect.New(held.Type()).Elem()
	copied.Set(held)
	if err := walk(copied, path, visit); err != nil {
		return err
	}
	value.Set(copied)
	return nil
}

// walkStruct walks the exported fields of a struct. An embedded struct without a json name adds
// its fields to the path of the struct, as encoding/json does. An embedded struct of an unexported
// type cannot be changed through reflection: one that holds a secret is an error.
func walkStruct(value reflect.Value, path string, visit SecretVisitor) error {
	structType := value.Type()
	for i := range structType.NumField() {
		field := structType.Field(i)
		if !field.IsExported() {
			if field.Anonymous && typeHoldsSecret(field.Type, nil) {
				return fmt.Errorf("%s: %w: %s", pathLabel(path), errUnexportedEmbedded, field.Type)
			}
			continue
		}
		name, skip := jsonName(field)
		if skip {
			continue
		}

		fieldPath := path + "/" + escapePointerToken(name)
		if field.Anonymous && !hasJSONName(field) {
			fieldPath = path
		}
		if err := walk(value.Field(i), fieldPath, visit); err != nil {
			return err
		}
	}
	return nil
}

// typeHoldsSecret reports whether a value of type t contains a secret.Ref in its own memory or
// behind pointers, slices and maps. Interfaces are not followed: their content is not known from
// the type. seen holds the struct types being checked, to stop on recursive types.
func typeHoldsSecret(t reflect.Type, seen map[reflect.Type]bool) bool {
	if t == refType {
		return true
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return typeHoldsSecret(t.Elem(), seen)
	case reflect.Map:
		return typeHoldsSecret(t.Elem(), seen)
	case reflect.Struct:
		if seen[t] {
			return false
		}
		if seen == nil {
			seen = make(map[reflect.Type]bool)
		}
		seen[t] = true
		for i := range t.NumField() {
			if typeHoldsSecret(t.Field(i).Type, seen) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// walkMap walks the values of a map through addressable copies written back to the map.
func walkMap(value reflect.Value, path string, visit SecretVisitor) error {
	if value.IsNil() || !canHoldSecret(value.Type().Elem()) {
		return nil
	}

	iter := value.MapRange()
	for iter.Next() {
		key := iter.Key()
		copied := reflect.New(value.Type().Elem()).Elem()
		copied.Set(iter.Value())
		if err := walk(copied, path+"/"+escapePointerToken(fmt.Sprint(key.Interface())), visit); err != nil {
			return err
		}
		value.SetMapIndex(key, copied)
	}
	return nil
}

// canHoldSecret reports whether a value of type t may contain a secret.Ref.
func canHoldSecret(t reflect.Type) bool {
	if t == refType {
		return true
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Struct, reflect.Slice, reflect.Array, reflect.Map:
		return true
	default:
		return false
	}
}

// jsonName returns the name encoding/json uses for field, and whether the field is skipped.
func jsonName(field reflect.StructField) (string, bool) {
	tag := field.Tag.Get("json")
	if tag == "-" {
		return "", true
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		name = field.Name
	}
	return name, false
}

// hasJSONName reports whether field has an explicit name in its json tag.
func hasJSONName(field reflect.StructField) bool {
	name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
	return name != ""
}

// escapePointerToken escapes a JSON Pointer reference token (RFC 6901).
func escapePointerToken(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

// pathLabel returns path, or a label for the document when path is empty.
func pathLabel(path string) string {
	if path == "" {
		return rootPathLabel
	}
	return path
}
