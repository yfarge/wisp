package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/BurntSushi/toml"
)

// File is a config.toml read once and split by top-level key. Each domain
// decodes its own section with Decode; Undecoded then reports the keys no
// domain claimed.
type File struct {
	data      []byte
	undecoded []toml.Key
}

// Load reads the file at path. A missing file gives an empty File.
func Load(path string) (*File, error) {
	// Stat first so that an error other than a missing file reads "stat
	// <path>: ...", as it did before the config moved here.
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return &File{}, nil
		}
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Decoding into an empty struct decodes nothing, so every key in the
	// file starts out undecoded.
	meta, err := toml.Decode(string(data), &struct{}{})
	if err != nil {
		return nil, err
	}
	return &File{data: data, undecoded: meta.Undecoded()}, nil
}

// Decode decodes the top-level key or table into v, which must be a
// pointer. defined is false, with no error, when the file does not have the
// key, so the caller can keep its defaults.
func (f *File) Decode(key string, v any) (defined bool, err error) {
	if len(f.data) == 0 {
		return false, nil
	}
	target := reflect.ValueOf(v)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return false, fmt.Errorf("config: Decode %q needs a non-nil pointer, got %T", key, v)
	}
	// Decode a struct whose one field has the key as its toml name, so the
	// decoder marks the key and everything under it as decoded, as it would
	// when decoding the whole file into one struct. The field starts as a
	// copy of *v, so existing values are decoded onto as before.
	section := reflect.New(reflect.StructOf([]reflect.StructField{{
		Name: "Section",
		Type: target.Elem().Type(),
		Tag:  reflect.StructTag(fmt.Sprintf("toml:%q", key)),
	}}))
	section.Elem().Field(0).Set(target.Elem())
	meta, err := toml.Decode(string(f.data), section.Interface())
	if err != nil {
		return false, err
	}
	target.Elem().Set(section.Elem().Field(0))

	// A key is still undecoded only if no Decode call has used it.
	still := map[string]bool{}
	for _, k := range meta.Undecoded() {
		still[k.String()] = true
	}
	kept := f.undecoded[:0:0]
	for _, k := range f.undecoded {
		if still[k.String()] {
			kept = append(kept, k)
		}
	}
	f.undecoded = kept
	return meta.IsDefined(key), nil
}

// Undecoded returns the keys in the file that no Decode call has used, in
// the same form toml.Key.String gives them.
func (f *File) Undecoded() []string {
	var keys []string
	for _, k := range f.undecoded {
		keys = append(keys, k.String())
	}
	return keys
}

// ExpandTilde replaces a leading ~ in path with home.
func ExpandTilde(path string, home string) string {
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	if path == "~" {
		return home
	}
	return path
}
