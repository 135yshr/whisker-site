package types_test

import (
	"testing"

	"github.com/135yshr/whisker/pkg/types"
)

func TestRuneShapeSaysWhereARuneSits(t *testing.T) {
	r, i, s := types.RuneType{}, types.IntType{}, types.StringType{}
	opt := func(a types.Type) types.Type {
		return types.SumType{Name: "__Option", Args: []types.Type{a}}
	}
	res := func(a types.Type) types.Type {
		return types.SumType{Name: "__Result", Args: []types.Type{a, s}}
	}
	tests := []struct {
		t    types.Type
		want string
	}{
		{r, "r"},
		{i, ""},
		{s, ""},
		{nil, ""},
		{types.AnyType{}, ""},
		{types.ListType{Elem: r}, "[r]"},
		{types.ListType{Elem: i}, ""},
		{types.MapType{Val: r}, "{r}"},
		{types.FuncType{Return: r}, "F(r)"},
		{types.FuncType{Params: []types.Type{r}, Return: i}, ""},
		{types.FuncType{Return: opt(types.TupleType{Elems: []types.Type{r, i}})}, "F(O((r,_)))"},
		{types.MapType{Val: i}, ""},
		{types.ListType{Elem: types.MapType{Val: r}}, "[{r}]"},
		{types.TupleType{Elems: []types.Type{r, i}}, "(r,_)"},
		{types.TupleType{Elems: []types.Type{i, s}}, ""},
		{types.TupleType{Elems: []types.Type{i, types.ListType{Elem: r}}}, "(_,[r])"},
		{opt(r), "O(r)"},
		{opt(i), ""},
		{res(types.TupleType{Elems: []types.Type{r, i}}), "R((r,_))"},
		{res(s), ""},
		{types.AliasType{Name: "C", Underlying: r}, "r"},
		{types.GoType{Pkg: "p", Name: "R", Repr: r}, "r"},
	}
	for _, tc := range tests {
		if got := types.RuneShape(tc.t); got != tc.want {
			t.Errorf("RuneShape(%v) = %q, want %q", tc.t, got, tc.want)
		}
	}
}
