" Vim syntax file
" Language: Whisker (https://whisker.oreha.dev)

if exists('b:current_syntax')
  finish
endif

" Reserved words
syn keyword whiskerKeyword fn type import
syn keyword whiskerConditional if else match
" Reserved only so the compiler can refuse them
syn keyword whiskerRetired let return for break continue

" Names. A later rule wins over an earlier one, so the general ones come first
syn match whiskerTypeName '\<\u\w*\>'
syn match whiskerFuncCall '\<\l\w*\ze('
syn match whiskerFuncDef '\<fn\s\+\zs\h\w*'

" Contextual keywords: each means something in one position only
syn match whiskerKeyword '\<effect\>\ze\s\+fn\>'
syn match whiskerKeyword '\<import\s\+\zsgo\>\ze\s*"'
syn match whiskerKeyword '\<type\s\+\h\w*\%(\[[^\]]*\]\)\?\s\+\zsstruct\>'
syn match whiskerContract '^\s*\zs\%(requires\|ensures\)\>'

" Predeclared identifiers. The words are those of pkg/dialect/whisker.go
syn keyword whiskerBoolean true false
syn keyword whiskerType Int UInt Rune Float Bool String Unit Dynamic Decoder List Dict Option Result
syn keyword whiskerConstructor Some None Ok Err
syn keyword whiskerBuiltin print map filter fold flatMap each range exit
syn keyword whiskerBuiltin indexOf split join slice keys get find partition unwrapOr
syn keyword whiskerBuiltin assert assertEq assertNot assertViolates
syn keyword whiskerBuiltin parseInt parseFloat toString toFloat truncate toUInt toInt
syn keyword whiskerBuiltin toBytes toRunes runeToInt intToRune runesToString
syn keyword whiskerBuiltin asInt asFloat asString asBool asList asDict field optionalField
syn keyword whiskerBuiltin decode decodeMap decodeMap2 decodeMap3 decodeMap4 decodeMap5
syn keyword whiskerBuiltin decodeMap6 decodeMap7 decodeMap8 decodeAndThen decodeSucceed
syn keyword whiskerBuiltin decodeFail decodeOneOf
" Not in the lists above: `contains` is an argument of :syn keyword itself
syn match whiskerBuiltin '\<contains\>'

" Literals
syn match whiskerNumber '\<\d\+u\?\>'
syn match whiskerFloat '\<\d\+\.\d\+\>'
syn match whiskerEscape '\\["\\ntr]' contained
syn region whiskerString start='"' skip='\\.' end='"' oneline contains=whiskerEscape
" A rune: one character, or an escape (\n \t \r \\ \' or \u{hex})
syn match whiskerChar "'\%(\\[ntr\\']\|\\u{\x\+}\|[^\\']\)'"

" Operators
syn match whiskerOperator ':=\|==\|!=\|<=\|>=\|&&\|||\||>\|>>\|<<\|=>\|\.\.\|?'

" Comments
syn keyword whiskerTodo TODO FIXME XXX NOTE contained
syn match whiskerComment '//.*$' contains=whiskerTodo,@Spell
syn region whiskerComment start='/\*' end='\*/' contains=whiskerTodo,@Spell

hi def link whiskerKeyword Keyword
hi def link whiskerConditional Conditional
hi def link whiskerRetired Error
hi def link whiskerContract PreProc
hi def link whiskerBoolean Boolean
hi def link whiskerType Type
hi def link whiskerTypeName Type
hi def link whiskerConstructor Constant
hi def link whiskerBuiltin Function
hi def link whiskerFuncDef Function
hi def link whiskerFuncCall Function
hi def link whiskerNumber Number
hi def link whiskerFloat Float
hi def link whiskerString String
hi def link whiskerChar Character
hi def link whiskerEscape SpecialChar
hi def link whiskerOperator Operator
hi def link whiskerComment Comment
hi def link whiskerTodo Todo

let b:current_syntax = 'whisker'
