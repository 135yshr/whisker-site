package types_test

import (
	"testing"

	"github.com/135yshr/whisker/pkg/types"
)

func TestRuneType(t *testing.T) {
	r := types.RuneType{}
	if r.String() != "rune" {
		t.Errorf("String = %q", r.String())
	}
	if !r.Equals(types.RuneType{}) {
		t.Error("rune should equal rune")
	}
	if r.Equals(types.IntType{}) || (types.IntType{}).Equals(r) || r.Equals(types.StringType{}) {
		t.Error("rune equals only rune")
	}
	if types.IsNumeric(r) {
		t.Error("rune is not numeric")
	}
	if got := types.Spell(r); got != "Rune" {
		t.Errorf("Spell = %q", got)
	}
}
