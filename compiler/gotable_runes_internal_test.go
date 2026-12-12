package compiler

import (
	"go/importer"
	"go/token"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/135yshr/whisker/internal/gotable"
	"github.com/135yshr/whisker/pkg/types"
)

// The playground has no checker types for Go, so it reads a rune from a table
// made from Go's own declarations (gotable.RuneShapes). That table and the
// loader the compiler's checker reads must agree for every member, or the
// playground and a compiled program would read the same Go value differently.
func TestPlaygroundRuneTableAgreesWithTheLoader(t *testing.T) {
	imp := importer.ForCompiler(token.NewFileSet(), "source", nil)
	src := memSource{}
	for path := range gotable.Packages {
		pkg, err := imp.Import(path)
		if err != nil {
			t.Fatal(err)
		}
		src[path] = pkg
	}
	gp := newGoPackages(src, src.load)
	checked := 0
	for path, members := range gotable.Packages {
		for name, v := range members {
			if v.Kind() == reflect.Struct || v.Type() == reflect.TypeFor[reflect.Value]() {
				continue
			}
			if _, isType := v.Interface().(reflect.Type); isType {
				continue
			}
			written := string(unicode.ToLower(rune(name[0]))) + name[1:]
			m, err := gp.Member(path, written)
			if err != nil || m.Name != name {
				continue
			}
			var t0 types.Type
			switch {
			case m.Func != nil:
				value, fails := m.Func.Outcome()
				t0 = value
				if fails {
					t0 = types.SumType{Name: "__Result", Args: []types.Type{value, types.StringType{}}}
				}
			default:
				t0 = m.Type
			}
			if m.Func != nil && !m.Func.Variadic {
				var kinds strings.Builder
				has := false
				for _, p := range m.Func.Params {
					switch types.Peel(p.Type).(type) {
					case types.RuneType:
						kinds.WriteByte('r')
						has = true
					case types.IntType:
						kinds.WriteByte('i')
						has = true
					default:
						kinds.WriteByte('_')
					}
				}
				if !has {
					kinds.Reset()
				}
				if got := gotable.RuneParams[path+"."+name]; got != kinds.String() {
					t.Errorf("%s.%s: the parameter table has %q, the loader says %q", path, name, got, kinds.String())
				}
			}
			want := types.RuneShape(t0)
			if got := gotable.RuneShapes[path+"."+name]; got != want {
				t.Errorf("%s.%s: the table has %q, the loader says %q", path, name, got, want)
			}
			checked++
		}
	}
	if checked < 100 || !strings.Contains(strings.Join(shapeKeys(), " "), "unicode.ToUpper") {
		t.Errorf("only %d members compared", checked)
	}
}

func shapeKeys() []string {
	var keys []string
	for k := range gotable.RuneShapes {
		keys = append(keys, k)
	}
	return keys
}
