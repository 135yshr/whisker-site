# Whisker functional redesign — Step 1 (analysis of the current state) / Step 2 (proposed new specification)

> Status: **implemented** (confirmed with v0.59.2). Phases P1 to P8 and the later decisions are all implemented.
> This document is a record of the design and the implementation; the authoritative specification is `docs/spec.md`.
> §0 to §2 keep the proposal as it stood at v0.42.0 (`baaffab`). Where they disagree with the current language, "Decisions after the first implementation" at the end takes precedence.
> The limits that still remain are under "What was deferred" at the end. "Known limits and deferred items" is a record from the time P1 to P8 were implemented and contains items that no longer match the current specification.

---

## 0. Premises

- The proposal targets **Whisker** (`.wsk`, `fn` / `|>` / `match` / `import go`).
  Whisker's own syntax is read by its parser (`pkg/whisker/parser.go`); past it, **the AST, checker, codegen, interpreter and runtime** carry the semantics.
- The "`for` taken from Go" and the "bit-width integers" of the request exist only in Whisker (sized integers are Whisker-only).

---

# Step 1 — Analysis of the current state

## 1.1 Structure (the packages involved)

| Layer | Package | Size | Notes |
|---|---|---|---|
| Tokens | `pkg/token` | — | Neutral names (`FOR`, `BREAK`, `CONTINUE` …). Generated with stringer |
| Dialect table | `pkg/dialect/whisker.go` | — | 11 reserved words, the builtin name mapping, terms |
| Parser | `pkg/whisker/parser.go` | 1,427 lines | The Whisker-only parser |
| AST | `pkg/ast` | 853 lines | — |
| Types | `pkg/types` (+`sized.go`) | 421 lines | Gradual typing through `AnyType` |
| checker | `pkg/checker` | 3,306 lines + `match.go` 451 lines | Purity, exhaustiveness, tail-call detection |
| codegen | `pkg/codegen` | 2,912 lines | Two paths: typed (native Go) and boxed (the runtime's `Value`) |
| interpreter | `pkg/interpreter` | 1,520 lines | For the WASM playground. A change in semantics has to be reflected in both |
| builtins | `pkg/builtins` | — | A single table that carries `Purity` |
| Surrounding tools | formatter / linter / mutation / verify / leanexport | — | They refer to `RangeStmt` / `WhileStmt` |

Source assets: 30 `.wsk` files (`examples/whisker`, `testdata/whisker`).

## 1.2 Whisker's current reserved words and types

- Reserved words (11): `let` (only to be rejected) `fn` `return` `if` `else` **`for` `break` `continue`** `match` `type` `import`
- Contextual words: `struct` `interface` **`pure`** `catch` `requires` `ensures` `result` **`in`** `go`
- Predeclared types: `int` **`int8 int16 int32 int64 uint uint8 uint16 uint32 uint64`** `float` **`float32`** `float64` **`byte rune`** `bool` `string` `error` `list` `dict`
- Predeclared values: `true` `false` **`nil`**

## 1.3 Where the current language conflicts with the policy

Legend — 🔴 conflicts head-on with the policy / 🟡 partly in place, needs extending / 🟢 already as the policy says

| # | Policy | State | Current state and where it lives |
|---|---|---|---|
| 1 | Remove `for`/`break`/`continue` | 🔴 | Tokens `FOR`/`BREAK`/`CONTINUE`, the keywords in `dialect/whisker.go`, `whisker/parser.go:251-260` (the statement switch) and `:622 parseForStmt`, AST `RangeStmt`(ast.go:642) `WhileStmt`(:672) `BoltStmt`(:686) `SlinkStmt`(:696), checker `enterLoop/leaveLoops`(:192), `checkRangeStmt`(:1857), `checkWhileStmt`(:2827) and `checkLoopJump`(:2847), codegen `genRange`(:1928), `genTypedRange`(:1083) and `genElementRange*`, interpreter `execRange`(:383) and `execWhile`(:1434), runtime `rangeseq.go`; five linter rules, mutation, verify, leanexport and the formatter refer to them. Among the `.wsk` files, three use them: `fibonacci`, `fizzbuzz` and `sum` |
| 2 | Forbid reassignment and destructive change | 🟢 | **Already immutable**. `x = v` is an error in the parser (`parseAssign` :312) and the checker (:1220). Index assignment and field assignment do not exist as syntax (confirmed that `xs[0] = 1` is a parse error). `append`/`sort`/`reverse` return copies. What remains is only values that cross the Go bridge (already isolated by the "reading" semantics) and the reason for `for cond` to exist |
| 3 | Remove sized numeric types and wraparound | 🔴 | `types/sized.go`, `checker/sized.go`, `codegen/sized.go`, `runtime/rt/sized.go`, `types.ByteType` (21 references), `leanexport`, `codegen/prop.go`, `formatter/migrate.go`. The "Integers" section of `spec.md` **states the wraparound explicitly** (`uint8 255 + 1 == 0`), and a narrowing conversion keeps the low bits. Five `.wsk` files use them (`integers.wsk`, `conversions.wsk` and others) |
| 4 | Restrict unlimited calls through `import go` | 🟡 | The restriction applies only inside a `pure fn` (`checker.importPackageMember` :1539). Purity is opt-in, so **a default `fn` can call them freely**. Values that come from Go are dynamic (`AnyType`) and have no signature |
| 5 | Make everything an expression | 🔴 | `if` is a statement only (`IfStmt`, ast.go:615). `x := if c {1} else {2}` gives `unexpected if`. A block is not an expression. The implicit return applies only when "the body is a single expression". `match` is an expression, but a non-exhaustive `match` on a non-sum type returns `nil` |
| 6 | Pure by default, side effects isolated | 🔴 | Purity is opt-in (the contextual word `pure`, parser.go:268 → `FuncStmt.Pure` → checker `pureFuncs`/`checkPurity` :1396-1610). **A function type carries no effect information**, so a function with side effects can be passed as an argument of type `fn(int) int` (it cannot be tracked statically). There is also the rule "a `pure fn` cannot fail" (:1275), which contradicts v0.42's policy that a failure is a value |
| 7 | Exhaustiveness checking for ADTs | 🟡 | Implemented for sum types (`checker/match.go`). `_` is not needed when the match is exhaustive. **For a non-sum subject (int, string and so on) exhaustiveness is not required, and a missed case is `nil` at run time** |
| 8 | Non-destructive update syntax | 🔴 | None (confirmed that `{ p \| age: 2 }` is a parse error). Construction is by positional arguments only, `P("a", 1)` |
| 9 | Generics | 🔴 | No type variables. `list`/`dict` cannot have their element type written (inference only). For `Option`, the user defines `type Option struct { Some(value) None }` every time, and the fields are untyped (= any) |
| 10 | `>>` composition and the standard HOFs | 🟡 | `\|>` exists. `>>`/`<<` do not even exist as tokens. `map` `filter` `reduce` exist, but `fold`/`flat_map` do not |
| 11 | Tail-recursion optimization | 🟡 | **Turning a self tail call into a loop is already implemented** (checker `markTailCalls`, codegen `genTailLoop` :871, interpreter `tailCallSignal`). But only the statement `return f(...)` is covered. **A `match` arm or the tail position of an expression is not** (confirmed by transpiling that `count` written with `match` is not turned into a loop). Functions with contracts are excluded too. Mutual recursion is not supported |
| 12 | (Related) `nil` and truthiness | 🔴 | `nil` exists as a value, `head([])` is `nil`, and a condition of unknown type is evaluated by truthiness. A functional language should replace these with `unit` / `Option` |

### Findings

- **Immutability (#2), exhaustiveness (the sum-type part of #7) and the basis for TCO (#11) already exist**. They are not built from nothing.
- The three that are large in substance are **(a) becoming expression-oriented, (b) building effects into the types, and (c) generics**. Each needs changes to the checker's representation of types (`types.FuncType` and others).
- The removals (#1, #3) are mechanical, but they reach widely into the surrounding tools (linter/mutation/verify/leanexport/formatter).

---

# Step 2 — Proposed new specification (Whisker 2)

## 2.1 Reserved words

```ebnf
keyword = "fn" | "if" | "else" | "match" | "type" | "import" | "let" .
```

| Change | Word | Reason |
|---|---|---|
| Removed | `for` `break` `continue` | Iteration is done by recursion and HOFs alone |
| Removed (in stages) | `return` | The body is a block expression. An early exit is written with `if`/`match`/`?`. Deprecated in Phase 1, and already removed in Phase 2 (a compile error; decision 3 in §2.10, P8 in §2.11) |
| Kept | `let` | Reserved, as now, only to tell the user "write `x := ...`" |

Contextual words: `struct` `interface` `catch` `requires` `ensures` `result` `go`, plus **`effect`** (it has meaning only directly before `fn`).
`pure` and `in` are retired (`pure fn` becomes an error that says "remove `effect` / it is not needed", and `whisker fmt` removes it automatically).

## 2.2 Grammar (EBNF, centred on the changes)

```ebnf
Program    = { TopItem newline } .
TopItem    = ImportDecl | TypeDecl | FuncDecl | MethodDecl | Binding | Expr .
             (* the top level is an implicit effect context = Go's main *)

ImportDecl = "import" "go" [ identifier ] string_lit .

(* ---- type declarations (type parameters added) ---- *)
TypeDecl   = "type" TypeName [ TypeParams ]
             ( "=" Type | Type | "struct" StructBody | "interface" IfaceBody ) .
TypeParams = "[" TypeParam { "," TypeParam } "]" .
TypeParam  = TypeName [ Constraint ] .
Constraint = "comparable" | "ordered" .          (* only these two for now *)
StructBody = "{" ( { Field sep } | { Variant sep } ) "}" .
Variant    = TypeName [ "(" Field { "," Field } ")" ] .
Field      = identifier Type .                   (* the field type becomes required *)

(* ---- functions ---- *)
FuncDecl   = [ "effect" ] "fn" identifier [ TypeParams ]
             "(" [ Params ] ")" [ ResultType ] { Contract } Block .
MethodDecl = [ "effect" ] "fn" "(" identifier Type ")" identifier
             "(" [ Params ] ")" [ ResultType ] { Contract } Block .
Lambda     = [ "effect" ] "fn" "(" [ LParams ] ")" [ ResultType ] Block .
Contract   = ( "requires" | "ensures" ) Expr .

(* ---- block = expression ---- *)
Block      = "{" { BlockItem newline } [ Expr ] "}" .
BlockItem  = Binding | FuncDecl | Expr .         (* an Expr that is not last must have type unit *)
Binding    = identifier [ Type ] ":=" Expr .

(* ---- expressions ---- *)
Expr       = CatchExpr .
CatchExpr  = OrExpr [ "catch" ( Expr | identifier Block ) ] .
... (the || && == < levels are as they are now)
ComposeExpr= PipeExpr { ( ">>" | "<<" ) PipeExpr } .
PipeExpr   = AddExpr { "|>" AddExpr } .
Primary    = Literal | identifier | "(" Expr ")" | "(" ")"
           | IfExpr | MatchExpr | Lambda | ListLit | DictLit | UpdateExpr
           | Primary ( Call | Index | Member | "?" ) .
IfExpr     = "if" Expr Block [ "else" ( IfExpr | Block ) ] .
MatchExpr  = "match" Expr "{" MatchArm { sep MatchArm } "}" .
MatchArm   = Pattern [ "if" Expr ] "=>" ( Block | Expr ) .
UpdateExpr = "{" Expr "|" FieldInit { "," FieldInit } "}" .
FieldInit  = identifier ":" Expr .
DictLit    = "{" [ string_lit ":" Expr { "," string_lit ":" Expr } ] "}" .

(* ---- types ---- *)
Type       = TypeName [ "[" Type { "," Type } "]" ] | FuncType | "(" ")" .   (* "()" is another spelling of unit *)
FuncType   = [ "effect" ] "fn" "(" [ Type { "," Type } ] ")" [ ResultType ] .
ResultType = Type [ "|" "error" ] .
```

**Resolving the syntactic ambiguities**

- When `{` comes in expression position: if `}` or `string_lit ":"` follows, it is a `DictLit`; otherwise an `Expr` is read, and if `|` follows, it is an `UpdateExpr`.
  A block expression on its own appears only in **body position** (a function, a lambda, `if`/`else`, or directly after the `=>` of a `match` arm).
  To return a dict literal from a `match` arm, wrap it in parentheses: `( {...} )`.
- The `[` of type parameters appears only in declaration position (`fn name[`, `type Name[`) and in type position, so it does not collide with the index `xs[i]`.
  Explicit type application `f[int](x)` is **not introduced** (it is inferred at the call).
- `>>` is not used by any token today, so adding the new tokens `COMPOSE_R`/`COMPOSE_L` is all it takes (`>` does not appear in type position either).
- `|` appears, as now, in only two places: `T | error` in type position, and the separator of `UpdateExpr`.

## 2.3 The type system

### Basic types (the type names stay lowercase, as now)

The names of the built-in types stay lowercase (`int` `float` `bool` `string` `error` `list` `dict`, and the new `unit`). The generic forms are `list[T]` / `dict[V]`. User-declared types and type parameters are PascalCase (`Option[T]`, `Result[T, E]`).

| Type | Meaning | Change from the current language |
|---|---|---|
| `int` | 64-bit signed. **Overflow is a defect** (exit code 3). It does not wrap around | Same name (`int8`…`uint64`, `uint`, `byte`, `rune` are removed) |
| `float` | IEEE 754 binary64 | Same name (`float32` and `float64` are removed) |
| `bool` / `string` | As now | None |
| `unit` | Has exactly one value, `()`. The result of `print` and the like | (New. Replaces `nil`) |
| `list[T]` / `dict[V]` | An immutable list / an immutable dict with string keys | The element type can now be written |
| `error` | A failure value | None |
| `fn(A) B` / `effect fn(A) B` | A pure function type / a function type with effects | Adds the distinction of effects |

- The type names and the conversion functions (`int(v)` `float(v)` `string(v)`) coexist under the same spelling (types and functions are in separate namespaces, as now).
- `int` arithmetic: `+ - *` are checked (the equivalent of `math/bits`). For `/` and `%`, division by zero and `MinInt / -1` are defects. An integer literal that does not fit in the range of `int` is a compile error.
- `int` and `float` do not mix (as now). The conversions are `float(n)` / `int(x)` (truncating).
- When the Go FFI returns a value that does not fit in `int`, the current behaviour of "keeping it as opaque" stays.
- `to_bytes(s)` returns a `list[int]` (0–255). There is no `byte` type.

### Retiring `nil` and truthiness

- `nil` is retired. "There is no value" is `Option[T]`, and "it returns no meaningful value" is `unit`.
- A condition (`if`, a guard, `&&` `||` `!`) is `bool` only. A value of unknown (gradual) type that is not a `bool` at run time is a defect.
- `head(xs)` returns an `Option[T]`. A `match` never fails to hit an arm at run time (§2.5).

### Generics (parametric polymorphism)

```whisker
type Option[T] struct {
  Some(value T)
  None
}

type Pair[A, B] struct { first A, second B }

fn mapOption[A, B](o Option[A], f fn(A) B) Option[B] {
  match o {
    Some(x) => Some(f(x)),
    None    => None,
  }
}

fn maxOf[T ordered](a T, b T) T { if a > b { a } else { b } }
```

- Type arguments are inferred by **unifying locally at the call site** (not full HM let-polymorphism; about the same as Go).
- The operations available on a type parameter: none (the default) / `==` `!=` with `comparable` / the comparison operators as well with `ordered`.
- A method cannot introduce new type parameters (matching the limits of Go's generics; write a free function if you need one).
- The relation to gradual typing: a binding or a lambda parameter without an annotation is inferred as before, and is `Any` (an internal type) if it cannot be inferred.
  Passing `Any` to a generic function instantiates the type variable to `Any`, and the boxed version is used.

### The type of failure: unifying `T | error` and `Result[T, E]`

```whisker
type Result[T, E] struct {
  Ok(value T)
  Err(Error E)
}
```

- `T | error` is redefined as **syntactic sugar for `Result[T, error]`**. `?` and `catch` can be used on any `Result[T, E]`
  (for `?`, the `E` has to match the caller's).
- It can be matched with `Ok(v)` / `Err(e)`. A failure is a value, so **a pure function can return `T | error` too** (the current rule "a pure fn cannot fail" is dropped).
- `err("msg")` becomes a **pure** function that only creates an `error` value.

### Effects (side effects)

| Subject | Rule |
|---|---|
| `fn` | **Pure by default**. It cannot call functions with effects, builtins with effects, or members of Go packages. It cannot refer to a function with effects as a value either |
| `effect fn` | Can call anything |
| Top-level statements | An implicit `effect` context (the program's `main`) |
| Test functions (`test_` `example_` `prop_` `fuzz_`) | Implicitly `effect` (because they are the entry points the runner calls) |
| Lambdas | Inferred from the body. If it contains a call with effects, its type is `effect fn(...)`. It can also be written explicitly as `effect fn(x) { ... }` |
| Subtyping | `fn(A) B` is a subtype of `effect fn(A) B` (a pure function can be passed where one with effects is expected; the reverse is not allowed) |
| Defects | Division by zero, overflow, a contract violation and any abnormal exit that is not `exit` are **not effects** (treated the same way as Haskell's `error`) |
| Contract expressions | The expressions of `requires` / `ensures` have to be pure (as now) |

Builtins with effects: `print` `exit` `assert` `assert_eq` `assert_not` `assert_violates` `each`. Every other builtin is pure.

```whisker
fn greet(name String) String { "Hello, " + name }        // pure
effect fn mainLoop(names List[String]) Unit {
  each(names, fn(n) { print(greet(n)) })                  // the lambda is inferred to be effect
}
fn bad(x Int) Int { print(x); x }                         // error: the pure function bad cannot call print, which has an effect
```

### The Go FFI boundary

- `import go "pkg"` can be written only at the top level (as now).
- **Every member of a Go package is typed as `effect fn(...) Any`**. So it can be called only from an `effect fn` or from the top level.
- The return value is dynamic (`Any`) as before. Before passing it to pure code, settle its type inside the `effect fn` with a conversion such as `int(...)` or with `match`.
- (Phase 2) Add an external function declaration that is typed and declares purity:
  ```whisker
  extern fn sqrt(x Float) Float = go "math.Sqrt"          // declared pure (the user's responsibility)
  extern effect fn now() Int  = go "time.Now().UnixNano"
  ```
  Phase 1 does not include this and starts with "Go is always effect".

## 2.4 Expression-oriented semantics

- The value of a **block** is its last expression. If it ends with a binding or a function declaration, or is empty, it is `unit`. An expression that is not last has to have type `unit` (this prevents forgetting to use a value; a value that is not needed is discarded explicitly with `_ := e`).
- **`if`**: with an `else`, its type is the unification of the types of both branches. Without an `else`, the then branch has to be `unit`, and the whole expression is `unit` too.
  Anything else is the error `if without else must have type unit; this branch is int`.
- **Mixed branches of `T` and `T | error`** are lifted to `T | error` (the same rule as the current `return`).
- A **function body** is a block expression, and its value is the return value. It is unified with the declared result type. A named function that omits the result type is `unit`.

```whisker
fn classify(n Int) String {
  if n % 15 == 0 { "FizzBuzz" }
  else if n % 3 == 0 { "Fizz" }
  else if n % 5 == 0 { "Buzz" }
  else { toString(n) }
}

fn divide(a Int, b Int) Int | Error {
  if b == 0 { err("division by zero") } else { a / b }
}
```

## 2.5 `match` and exhaustiveness

- **Every `match` has to be exhaustive**. Sum types, `bool` (`true` and `false`), `Option` and `Result` can be covered by listing the cases.
  An infinite type such as `int` or `string` needs `_` or a binding pattern. A match that is not exhaustive is a compile error (the old "`nil` at run time" is retired).
- `_` is not needed when the match is exhaustive (as now). **A `_` after the cases are already covered, or an unreachable arm, is a lint warning** (`unreachable-arm`).
- An arm with a guard does not count toward exhaustiveness (as now).
- Struct patterns can also be written with names (Phase 2): `User(name: n, ..)`.

## 2.6 Non-destructive update of structs

```whisker
type User struct { name String, age Int }

u  := User("tama", 20)
u2 := { u | age: 21 }            // u does not change
u3 := { u | age: u.age + 1, name: "mike" }
```

- The left side is of a struct type (or a value with a single variant). A value of a sum type is allowed only when every variant has all the named fields.
- A field that does not exist, a value whose type does not fit, and the same field given twice are compile errors.
- codegen emits a Go value copy plus field assignments (safe, because a Go struct is a value type). For boxed values a copy function is added to `rt`.

## 2.7 Function composition and the standard higher-order functions

| Operator | Meaning | Precedence |
|---|---|---|
| `f >> g` | `fn(x) { g(f(x)) }` | One level looser than `\|>` |
| `f << g` | `fn(x) { f(g(x)) }` | Same as above |
| `x \|> f(a)` | `f(x, a)` (as now) | As now |

The effect of a composition is "effect if either one is effect".

## 2.8 The standard library (minimal)

Once generics are in, most of it can be provided by **a prelude written in Whisker itself** (an embedded `prelude.wsk`).

| Group | Function | Type |
|---|---|---|
| Lists | `map` | `fn[A, B](list[A], fn(A) B) list[B]` |
| | `filter` | `fn[A](list[A], fn(A) bool) list[A]` |
| | `fold` | `fn[A, B](list[A], B, fn(B, A) B) B` (the old name `reduce` is a compile error that points to `fold`) |
| | `flat_map` | `fn[A, B](list[A], fn(A) list[B]) list[B]` |
| | `range` | `fn(int, int) list[int]` (a half-open interval; the replacement for `for i in a..b`) |
| | `len` `append` `concat` `reverse` `sort[T ordered]` `tail` | Their current meaning |
| | `head` / `find` | `→ Option[T]` |
| | `any` / `all` | `fn[A](list[A], fn(A) bool) bool` |
| Effects | `each` | `effect fn[A](list[A], effect fn(A) unit) unit` (the replacement for `for x in xs { print(x) }`) |
| | `print` `exit` | effect |
| Option/Result | `Some` `None` `Ok` `Err` | Types of the prelude |
| | `unwrap_or` `map_option` `and_then` `map_result` | Pure |
| Strings | `upper` `lower` `trim` `split` `join` `replace` `contains` `index_of` `slice` `pad` | As now (pure) |
| Conversions | `int` `float` `string` `to_bytes` `to_runes` `round` | As now (`int(string)` is `int \| error`) |
| Tests | `assert` `assert_eq` `assert_not` `assert_violates` | effect (used inside test functions) |

The HOFs (`map` `filter` `fold` `flat_map` `any` `all`) accept **pure functions only**. Iteration with effects uses `each`.
(Effect polymorphism, `fn[e]`, is not introduced; it is not worth the complexity.)

## 2.9 Tail-recursion optimization

- **Tail position** is redefined in terms of expressions: the last expression of the function body block → the last expression of each branch of an `if`/`else` → the body of each `match` arm → the last expression of a nested block.
  (The fallback of a `catch`, the operands of a binary operation and the inside of a `?` are not tail positions.)
- A function that contains a self tail call is converted in codegen with the existing `genTailLoop` scheme (a labelled `for` + simultaneous reassignment of the arguments + `continue`).
  An expression body is first lowered into statement form, "write a Go `return` at each tail position", and then turned into a loop.
- The interpreter uses the existing `tailCallSignal` with the same test for tail position.
- Functions with contracts: the scheme is extended to check `requires` at the head of every iteration and `ensures` on the final return value, and the exclusion is dropped
  (the original arguments are saved in case `ensures` refers to them).
- Mutual recursion is out of scope (trampolining is considered for Phase 2). A note-level rule for "self recursion that is not in tail position" (`non-tail-recursion`) is added to `whisker lint`.

## 2.10 Decisions

The owner decided the former "items to decide" as follows.

1. **`effect` is a contextual word** — it has meaning only directly before `fn`. With the loops gone, the AST's `RangeStmt` / `WhileStmt` and the like can eventually be removed too.
2. **The type names stay lowercase, as now** — `int` `float` `bool` `string` `error` `list` `dict` and the new `unit`. The generic forms are `list[T]` / `dict[V]`. User-declared types and type parameters stay PascalCase (`Option[T]`, `Result[T, E]`). There is no move to capitalized names and no migration through deprecated aliases.
3. **`return` is removed in stages** — Phase 1: deprecated (a lint warning, and `whisker fmt` migrates automatically whatever can be rewritten mechanically). Phase 2: removed (**done**). `return` is a compile error, and the word stays reserved. `fmt` reads old sources and rewrites the `return`s that can be taken out without duplicating code. The lint rule `no-return` was removed.
4. **`int` is 64-bit signed** — overflow is a defect (exit code 3). There is no wraparound. The sized integer types are removed. Arbitrary precision (`math/big`) is not adopted.
5. **Side effects are written with `effect fn`** — an `IO[T]` type is not adopted.

## 2.11 Proposed implementation phases (the outline of Step 3)

| Phase | Contents |
|---|---|
| P1 | The iteration builtins (`range` `each` `flat_map`; Whisker's `reduce` renamed to `fold`) |
| P2 | Removing the loops (`for`/`break`/`continue`) |
| P3 | Removing the sized integers + a checked `int` (overflow is a defect) |
| P4 | Pure by default + `effect`, removing `pure`/`in` |
| P5 | Becoming expression-oriented (the `if` expression, the value of a block, `unit`, exhaustive `match` everywhere) |
| P6 | The record update syntax + `>>`/`<<` |
| P7 | Generics (the `Option`/`Result` prelude, `T \| error` = `Result[T, error]`) |
| P8 | TCO in the tail position of expressions + the lint that deprecates `return` (the removal is done, in Phase 2) |

Each phase is committed in a state where `go test ./...` passes on its own. The migration of the `.wsk` files, the goldens and the documents is done inside each phase, together with the change it belongs to.

## Implementation status

P1 to P8 are implemented. Each item is written after confirming the implementation (confirmed with `whisker run` / `whisker export lean` and by grepping the source).

| Phase | What was implemented |
|---|---|
| P1 | Added `range` `each` `flat_map`. Whisker's `reduce` was renamed to `fold`, and the checker reports the old name with an error that points to the new one. `whisker fmt` rewrites `reduce` to `fold` (only when the program does not declare something of the same name). |
| P2 | Removed `for`/`break`/`continue`. They stay reserved words, and the parser points to what replaces them. |
| P3 | `int` is 64-bit signed and checked. Overflow is a defect. The sized integer types were removed. |
| P4 | Functions are pure by default. Side effects are stated with `effect fn`, and the checker (`pkg/checker/effects.go`) checks them. `pure`/`in` were removed. `whisker fmt` takes out `pure` (before `fn`) automatically. |
| P5 | The `if` expression, the value of a block, `unit`, and function bodies, `if`/`else` and `match` arms returning their last expression as the value. A condition is `bool` only. `assert`/`assert_not` and the contract clauses (`requires`/`ensures`) accept `bool` only as well: a checker error when the value is statically known not to be a bool, and otherwise the defect `condition must be bool, got X` at run time. |
| P6 | The record update syntax `{ r \| field: v }` and the composition operators `>>` / `<<`. |
| P7 | Generics (by type erasure), the `Option`/`Result` prelude, `T \| error` = `Result[T, error]`, and the `ordered`/`comparable` constraints. |
| P8 | TCO for self tail calls (through `if` and `match`), covering functions with contracts too. `return` was deprecated and warned about by the lint rule `no-return` (later removed in Phase 2: they are compile errors, and `no-return` was removed too). `fmt` rewrites what can be taken out mechanically: (a) a `return e` at the end of the body, (b) each `return` in a trailing `if`/`else` (an else-if chain) or in `match` arms, (c) an early exit directly under the function body, `if c { return a }` + the rest → `if c { a } else { the rest }`, (d) a bare `return` at the end of a function that returns no value (`unit`/`error`/no result type). It does not touch functions with contracts, a return inside a lambda or a handler, or a function that cannot be rewritten safely as a whole. The sample and test programs were migrated, and the playground and the site's examples were fixed. |

### Known limits and deferred items

> This is a record from the time P1 to P8 were implemented and has not been rewritten. It contains items that later decisions resolved or changed, such as `?` working only on `T | error`, the limit on the failure forms of `Ok`/`Err`, and the absence of an error for unused values. For the current limits, see "What was deferred" at the end and the specification.

- **The loophole of gradual typing**: a call on a value of unknown type (gradual `any`) is not effect-checked (stated in `effects.go`). Also, passing a builtin with effects as a value to a parameter of pure type (for example passing `print` to `fn run(f fn(int) unit, ...)`) is not detected.
- **`verify` / `export lean`**: they model `int` as a fixed-width integer (that wraps around), which differs from the overflow defect at run time. They skip generic functions and do not translate the `if` expression (an `if` in value position, such as in a binding) (`skipped: ... is not supported`).
- **`?`** can be used only on `T | error`. It cannot be used on a `Result[T, E]` (where `E` is not `error`); that is taken apart with `Ok`/`Err` in a `match`.
- **The failure forms of `Ok`/`Err`** are valid only in a `return` and inside `match` patterns.
- **Sum types** (a struct with variants) cannot be record-updated.
- Only `int` and `float` satisfy the **`ordered`** constraint (`string` is `comparable` only).
- **There is no let-polymorphism**: only functions with declared type parameters are polymorphic. A bound lambda is not generalized.
- **There is no TCO for mutual recursion** (self tail calls only). The `non-tail-recursion` lint planned in §2.9 is not implemented either.
- **`return` is removed**: it is a compile error (the lint rule `no-return` was removed too). The forms `fmt` does not rewrite (those where taking the `return` out would duplicate the rest of the block into several branches, for example `if a { if b { return 1 } } return 2`) are fixed by hand.
- **No error for unused values**: discarding the value of an expression statement that is not last (such as a line with only `x + 1`) is not an error.

---

## Decisions after the first implementation

After P1 to P8 were implemented, the design was settled as follows. §0 to §2 above and "Implementation status" are the proposal and the record of that time and have not been rewritten. Where they disagree (`T | error`, `catch`, `err`, `?` working only on `T | error`, no error for unused values, the handling of sized integers and so on), this section takes precedence. The authoritative specification is `docs/spec.md`.

### What was removed

- **Loops and reassignment**: `for`/`break`/`continue` and reassignment. Iteration is done by recursion and higher-order functions alone (`map` `filter` `fold` `each` `range`).
- **Sized integers**: `int8` … `uint64`, `byte`, `rune`, `float32`. `Int` is 64-bit signed, and overflow is a defect (exit code 3). There is just one unsigned type, the 64-bit `UInt`.
- **The built-in error type and the forms around it**: `T | error`, `catch`, `err`, and the built-in `Error` type.
- **Methods and interfaces**: `fn (x T) m()` and `interface`. Behaviour is written as an ordinary function that takes the value as its first argument. A closed set of cases is a sum type, and behaviour that the caller chooses is a function argument.
- **The standard modules `file` / `http` / `json`**: files, HTTP and JSON use Go's `os`, `net/http` and `encoding/json` through `import go`.
- **The conversion functions**: `int()` / `float()` / `string()` and `to_int` / `to_bytes` / `to_runes` / `round`. There are only seven conversions: `parseInt` `parseFloat` `toString` `toFloat` `truncate`, and `toUInt` `toInt` between `Int` and `UInt`. Any conversion beyond those is done from effect code with a Go package. `to_bytes` came back as the pure builtin `toBytes(s)`, which gives the bytes of a `String` as a `List[Int]` (0 to 255); `to_runes` came back as `toRunes(s)`, which gives the code points of a `String` as a `List[Rune]`, with `runeToInt`, `intToRune` and `runesToString` to cross between a `Rune` and an `Int` or a `String`; `round` stays out.
- **`return` is removed**. It is a compile error, and `fmt` rewrites what can be taken out mechanically. The lint rule `no-return` was removed.

### Expressions and effects

- Everything is an expression, and a function returns its last expression. `if`/`else`, `match` and blocks have values too.
- Functions are pure by default. Side effects are stated with `effect fn`.
- `match` has to be exhaustive. A condition is `Bool` only.
- An unused non-unit value is a compile error. To discard one on purpose, write `_ := …`.

### Errors

- `Result` is the only mechanism for failure: `Result` / `Ok` / `Err`, and `Option` / `Some` / `None`.
- The type of a failure is a sum type you declare yourself, `String`, or `Option` (when no reason is needed).
- `?` has four forms: `r?`, `r ? f` (maps the error with `f` and passes it on), `o ? f` (turns an `Option` into an `Err`), and `o?` (inside a function that returns an `Option`). `?` can be used on any `Result[T, E]` (`E` has to be assignable to the error type the function declares).
- `parseInt` / `parseFloat` return an `Option`. A Go call whose last result is an `error` returns a `Result[T, String]`.
- A Go output argument is written as `_` in the call (for example `json.unmarshal(text, _)`). The bridge creates the target and returns it as the result.
- A value of unknown type (`Dynamic`) is read as a `T` with an Elm-style decoder, `Decoder[T]`. `decode` returns a `Result[T, String]`, and every decoder builtin is pure.

### Data and patterns

- Record update `{u | f: v}`. Composition `>>` / `<<`. Generics. A self tail call runs as a loop.
- List patterns `[]` `[x, ..rest]`. Tuples `(a, b)`, tuple patterns and destructuring bindings.
- `partition`: splits a list of `Result`s into a list of the values and a list of the errors.
- The contracts `requires` / `ensures` / `result` are unchanged.

### Names

- Whisker's builtin functions are camelCase (`map` `filter` `fold` `flatMap` `unwrapOr` `parseInt` `toString` …), and its built-in types are PascalCase (`Int` `Float` `Bool` `String` `List[T]` `Dict[V]` `Unit` `Option[T]` `Result[T, E]`). User-defined functions, bindings, parameters and fields are camelCase, and test functions are `testXxx` `propXxx` `fuzzXxx` `exampleXxx`. A Go member is written with its first letter in lowercase (`strings.toUpper`).
- `fmt` does the migration automatically: `whisker fmt` rewrites old names to new ones (snake_case → camelCase, `int` → `Int`, `string(v)` → `toString(v)`, `reduce` → `fold`), and takes out `pure` and the `return` that can be removed mechanically.

### Implementation status

| Item | Status |
|---|---|
| Removing loops and reassignment | Implemented |
| Removing sized integers | Implemented |
| Removing `T \| error` / `catch` / `err` / the built-in error type | Implemented |
| Removing methods and interfaces | Implemented |
| Removing the `file` / `http` / `json` modules | Implemented |
| Removing the conversion functions (`int()` `float()` `string()` `to_int` `to_bytes` `to_runes` `round`) | Implemented |
| Everything is an expression, pure by default, `effect fn` | Implemented |
| Exhaustiveness checking for `match` | Implemented |
| The compile error for unused values, and discarding with `_` | Implemented |
| `Result` / `Option` as the only mechanism for failure | Implemented |
| The four forms of `?` (`r?` `r ? f` `o ? f` `o?`) | Implemented |
| `parseInt` / `parseFloat` return an `Option`; a Go `error` is a `Result[T, String]` | Implemented |
| The Go output argument `_` | Implemented |
| The unsigned integer `UInt` and the conversions `toUInt` / `toInt` | Implemented |
| The Elm-style JSON decoder `Decoder[T]` | Implemented |
| Record update, composition `>>` / `<<`, generics | Implemented |
| Self tail calls run as loops | Implemented |
| List patterns, tuples and tuple patterns, `partition` | Implemented |
| Keeping the contracts (`requires` / `ensures` / `result`) | Implemented |
| The naming conventions (camelCase / PascalCase) | Implemented |
| Automatic migration by `fmt` | Implemented |
| Removing `return` (a compile error and the `fmt` rewrite; the `no-return` lint was removed) | Implemented |

### What was deferred

- **`verify` / `export lean` do not yet support every list pattern and tuple**: both handle list patterns, tuples and destructuring bindings. `verify` treats a list as an SMT algebraic data type and a tuple as one symbol per element, and proves a self recursion on the rest that a list pattern took, by replacing it with the function's own contract, as an induction on the length. `export lean` writes them out as Lean's `List` and `×` and as structural recursion. What is still unsupported is, in `verify`, lists of tuples and any other recursion, and in `export lean`, ranges and names to compare against inside list or tuple patterns; each is reported as `skipped` with a reason. `mutation` is supported: it mutates the elements of a tuple and the values of a destructuring binding, and the literals and ranges a pattern compares against, and it swaps the length condition of a list pattern (`[a, b]` ↔ `[a, b, .._]`).
