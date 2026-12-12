package compiler

import (
	"go/importer"
	"go/token"
	gotypes "go/types"
	"strings"
	"testing"

	"github.com/135yshr/whisker/internal/gotable"
	"github.com/135yshr/whisker/pkg/types"
)

// The table of the playground (gotable.RuneMethods) and the loader the
// compiler's checker reads agree for the methods too: a method that answers a
// rune is a Rune in both, and in neither otherwise.
func TestPlaygroundRuneMethodsAgreeWithTheLoader(t *testing.T) {
	imp := importer.ForCompiler(token.NewFileSet(), "source", nil)
	checked, withRune := 0, 0
	for path := range gotable.Packages {
		pkg, err := imp.Import(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range pkg.Scope().Names() {
			tn, ok := pkg.Scope().Lookup(name).(*gotypes.TypeName)
			if !ok || !tn.Exported() || tn.IsAlias() {
				continue
			}
			named, ok := tn.Type().(*gotypes.Named)
			if !ok || named.TypeParams().Len() > 0 || gotypes.IsInterface(named) {
				continue
			}
			members := newGoMembers(named)
			if st, isStruct := named.Underlying().(*gotypes.Struct); isStruct {
				for f := range st.Fields() {
					if !f.Exported() {
						continue
					}
					m, ok := members.Lookup(f.Name())
					if !ok || m.Type == nil {
						continue
					}
					key := gotypes.TypeString(named, nil) + "." + strings.ToLower(f.Name())
					if got, want := gotable.RuneMethods[key], types.RuneShape(m.Type); got != want {
						t.Errorf("field %s: the table has %q, the loader says %q", key, got, want)
					}
					checked++
				}
			}
			for sel := range gotypes.NewMethodSet(gotypes.NewPointer(named)).Methods() {
				fn, ok := sel.Obj().(*gotypes.Func)
				if !ok || !fn.Exported() {
					continue
				}
				m, ok := members.Lookup(fn.Name())
				if !ok || m.Func == nil {
					continue
				}
				value, fails := m.Func.Outcome()
				if fails {
					value = types.SumType{Name: "__Result", Args: []types.Type{value, types.StringType{}}}
				}
				key := gotypes.TypeString(named, nil) + "." + strings.ToLower(fn.Name())
				want := types.RuneShape(value)
				if got := gotable.RuneMethods[key]; got != want {
					t.Errorf("%s: the table has %q, the loader says %q", key, got, want)
				}
				checked++
				if want != "" {
					withRune++
				}
			}
		}
	}
	if checked < 100 || withRune < 3 {
		t.Errorf("compared %d methods, %d answering a rune", checked, withRune)
	}
}
