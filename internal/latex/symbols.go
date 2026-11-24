package latex

// class is a math atom's spacing class, after TeX's: it decides the gaps a
// formula is set with, since the spaces in the source do not count.
type class uint8

const (
	clsNone  class = iota
	clsOrd         // a letter, a digit, a braced group
	clsOp          // a large operator or a function name: sum, sin
	clsBin         // a binary operator: +, ×
	clsRel         // a relation or an arrow: =, ≤, →
	clsOpen        // an opening delimiter
	clsClose       // a closing delimiter
	clsPunct       // a comma or a semicolon
	clsSpace       // an explicit space, which takes the place of any gap
)

type symbol struct {
	text   string
	cls    class
	limits bool // an operator whose scripts go above and below in a display
}

func ord(s string) symbol     { return symbol{text: s, cls: clsOrd} }
func bin(s string) symbol     { return symbol{text: s, cls: clsBin} }
func rel(s string) symbol     { return symbol{text: s, cls: clsRel} }
func opening(s string) symbol { return symbol{text: s, cls: clsOpen} }
func closing(s string) symbol { return symbol{text: s, cls: clsClose} }
func op(s string) symbol      { return symbol{text: s, cls: clsOp} }
func lim(s string) symbol     { return symbol{text: s, cls: clsOp, limits: true} }

// symbols maps a control word to what it stands for.
var symbols = map[string]symbol{
	// Greek.
	"alpha": ord("α"), "beta": ord("β"), "gamma": ord("γ"), "delta": ord("δ"),
	"epsilon": ord("ϵ"), "varepsilon": ord("ε"), "zeta": ord("ζ"), "eta": ord("η"),
	"theta": ord("θ"), "vartheta": ord("ϑ"), "iota": ord("ι"), "kappa": ord("κ"),
	"varkappa": ord("ϰ"), "lambda": ord("λ"), "mu": ord("μ"), "nu": ord("ν"),
	"xi": ord("ξ"), "omicron": ord("ο"), "pi": ord("π"), "varpi": ord("ϖ"),
	"rho": ord("ρ"), "varrho": ord("ϱ"), "sigma": ord("σ"), "varsigma": ord("ς"),
	"tau": ord("τ"), "upsilon": ord("υ"), "phi": ord("ϕ"), "varphi": ord("φ"),
	"chi": ord("χ"), "psi": ord("ψ"), "omega": ord("ω"), "digamma": ord("ϝ"),
	"Gamma": ord("Γ"), "Delta": ord("Δ"), "Theta": ord("Θ"), "Lambda": ord("Λ"),
	"Xi": ord("Ξ"), "Pi": ord("Π"), "Sigma": ord("Σ"), "Upsilon": ord("Υ"),
	"Phi": ord("Φ"), "Psi": ord("Ψ"), "Omega": ord("Ω"),
	"varGamma": ord("Γ"), "varDelta": ord("Δ"), "varTheta": ord("Θ"), "varLambda": ord("Λ"),
	"varXi": ord("Ξ"), "varPi": ord("Π"), "varSigma": ord("Σ"), "varUpsilon": ord("Υ"),
	"varPhi": ord("Φ"), "varPsi": ord("Ψ"), "varOmega": ord("Ω"),

	// Letter-like.
	"infty": ord("∞"), "partial": ord("∂"), "nabla": ord("∇"), "hbar": ord("ℏ"),
	"hslash": ord("ℏ"), "ell": ord("ℓ"), "Re": ord("ℜ"), "Im": ord("ℑ"),
	"aleph": ord("ℵ"), "beth": ord("ℶ"), "gimel": ord("ℷ"), "wp": ord("℘"),
	"emptyset": ord("∅"), "varnothing": ord("∅"), "forall": ord("∀"), "exists": ord("∃"),
	"nexists": ord("∄"), "neg": ord("¬"), "lnot": ord("¬"), "top": ord("⊤"),
	"bot": ord("⊥"), "angle": ord("∠"), "measuredangle": ord("∡"), "triangle": ord("△"),
	"square": ord("□"), "Box": ord("□"), "blacksquare": ord("■"), "qed": ord("∎"),
	"Diamond": ord("◇"), "lozenge": ord("◊"), "clubsuit": ord("♣"), "diamondsuit": ord("♢"),
	"heartsuit": ord("♡"), "spadesuit": ord("♠"), "flat": ord("♭"), "natural": ord("♮"),
	"sharp": ord("♯"), "prime": ord("′"), "backprime": ord("‵"), "degree": ord("°"),
	"checkmark": ord("✓"), "dagger": ord("†"), "ddagger": ord("‡"), "S": ord("§"),
	"P": ord("¶"), "copyright": ord("©"), "pounds": ord("£"), "euro": ord("€"),
	"imath": ord("ı"), "jmath": ord("ȷ"), "complement": ord("∁"), "mho": ord("℧"),
	"Finv": ord("Ⅎ"), "eth": ord("ð"), "surd": ord("√"), "infin": ord("∞"),
	"ldots": ord("…"), "dots": ord("…"), "dotsc": ord("…"), "dotso": ord("…"),
	"cdots": ord("⋯"), "dotsb": ord("⋯"), "dotsm": ord("⋯"), "dotsi": ord("⋯"),
	"vdots": ord("⋮"), "ddots": ord("⋱"), "iddots": ord("⋰"),
	"therefore": rel("∴"), "because": rel("∵"),
	"%": ord("%"), "$": ord("$"), "#": ord("#"), "&": ord("&"), "_": ord("_"),
	"textbackslash": ord("\\"), "backslash": ord("\\"), "slash": ord("/"),
	"vert": ord("|"), "Vert": ord("‖"), "|": ord("‖"), "mid": rel("∣"),
	"nmid": rel("∤"), "colon": symbol{text: ":", cls: clsPunct},

	// Binary operators.
	"pm": bin("±"), "mp": bin("∓"), "times": bin("×"), "div": bin("÷"),
	"cdot": bin("⋅"), "ast": bin("∗"), "star": bin("⋆"), "circ": bin("∘"),
	"bullet": bin("∙"), "cap": bin("∩"), "cup": bin("∪"), "uplus": bin("⊎"),
	"sqcap": bin("⊓"), "sqcup": bin("⊔"), "vee": bin("∨"), "lor": bin("∨"),
	"wedge": bin("∧"), "land": bin("∧"), "setminus": bin("∖"), "smallsetminus": bin("∖"),
	"wr": bin("≀"), "diamond": bin("⋄"), "oplus": bin("⊕"), "ominus": bin("⊖"),
	"otimes": bin("⊗"), "oslash": bin("⊘"), "odot": bin("⊙"), "bigcirc": bin("○"),
	"amalg": bin("⨿"), "triangleleft": bin("◁"), "triangleright": bin("▷"),
	"lhd": bin("⊲"), "rhd": bin("⊳"), "unlhd": bin("⊴"), "unrhd": bin("⊵"),
	"ltimes": bin("⋉"), "rtimes": bin("⋊"), "boxplus": bin("⊞"), "boxtimes": bin("⊠"),
	"boxminus": bin("⊟"), "boxdot": bin("⊡"), "dotplus": bin("∔"), "divideontimes": bin("⋇"),
	"centerdot": bin("·"), "intercal": bin("⊺"), "barwedge": bin("⊼"), "veebar": bin("⊻"),
	"bmod": bin("mod"), "mod": bin("mod"),

	// Relations.
	"leq": rel("≤"), "le": rel("≤"), "geq": rel("≥"), "ge": rel("≥"),
	"leqslant": rel("⩽"), "geqslant": rel("⩾"), "leqq": rel("≦"), "geqq": rel("≧"),
	"neq": rel("≠"), "ne": rel("≠"), "equiv": rel("≡"), "approx": rel("≈"),
	"approxeq": rel("≊"), "sim": rel("∼"), "simeq": rel("≃"), "cong": rel("≅"),
	"propto": rel("∝"), "varpropto": rel("∝"), "ll": rel("≪"), "gg": rel("≫"),
	"lll": rel("⋘"), "ggg": rel("⋙"), "prec": rel("≺"), "succ": rel("≻"),
	"preceq": rel("⪯"), "succeq": rel("⪰"), "lesssim": rel("≲"), "gtrsim": rel("≳"),
	"lessgtr": rel("≶"), "gtrless": rel("≷"), "in": rel("∈"), "notin": rel("∉"),
	"ni": rel("∋"), "owns": rel("∋"), "subset": rel("⊂"), "supset": rel("⊃"),
	"subseteq": rel("⊆"), "supseteq": rel("⊇"), "subsetneq": rel("⊊"), "supsetneq": rel("⊋"),
	"nsubseteq": rel("⊈"), "nsupseteq": rel("⊉"), "sqsubset": rel("⊏"), "sqsupset": rel("⊐"),
	"sqsubseteq": rel("⊑"), "sqsupseteq": rel("⊒"), "perp": rel("⊥"), "parallel": rel("∥"),
	"nparallel": rel("∦"), "asymp": rel("≍"), "bowtie": rel("⋈"), "Join": rel("⋈"),
	"models": rel("⊨"), "vdash": rel("⊢"), "dashv": rel("⊣"), "vDash": rel("⊨"),
	"Vdash": rel("⊩"), "nvdash": rel("⊬"), "smile": rel("⌣"), "frown": rel("⌢"),
	"doteq": rel("≐"), "doteqdot": rel("≑"), "triangleq": rel("≜"), "coloneqq": rel("≔"),
	"eqqcolon": rel("≕"), "coloneq": rel("≔"), "Coloneqq": rel("⩴"), "eqcirc": rel("≖"),
	"circeq": rel("≗"), "bumpeq": rel("≏"), "Bumpeq": rel("≎"), "thicksim": rel("∼"),
	"thickapprox": rel("≈"), "nsim": rel("≁"), "ncong": rel("≇"), "nleq": rel("≰"),
	"ngeq": rel("≱"), "nless": rel("≮"), "ngtr": rel("≯"), "lneq": rel("⪇"),
	"gneq": rel("⪈"), "between": rel("≬"), "pitchfork": rel("⋔"),
	"lt": rel("<"), "gt": rel(">"), "vartriangleleft": rel("⊲"), "vartriangleright": rel("⊳"),
	"trianglelefteq": rel("⊴"), "trianglerighteq": rel("⊵"), "multimap": rel("⊸"),

	// Arrows.
	"to": rel("→"), "gets": rel("←"), "rightarrow": rel("→"), "leftarrow": rel("←"),
	"Rightarrow": rel("⇒"), "Leftarrow": rel("⇐"), "leftrightarrow": rel("↔"),
	"Leftrightarrow": rel("⇔"), "longrightarrow": rel("⟶"), "longleftarrow": rel("⟵"),
	"Longrightarrow": rel("⟹"), "Longleftarrow": rel("⟸"), "longleftrightarrow": rel("⟷"),
	"Longleftrightarrow": rel("⟺"), "implies": rel("⟹"), "impliedby": rel("⟸"),
	"iff": rel("⟺"), "mapsto": rel("↦"), "longmapsto": rel("⟼"), "uparrow": rel("↑"),
	"downarrow": rel("↓"), "updownarrow": rel("↕"), "Uparrow": rel("⇑"), "Downarrow": rel("⇓"),
	"Updownarrow": rel("⇕"), "nearrow": rel("↗"), "searrow": rel("↘"), "swarrow": rel("↙"),
	"nwarrow": rel("↖"), "hookrightarrow": rel("↪"), "hookleftarrow": rel("↩"),
	"rightharpoonup": rel("⇀"), "rightharpoondown": rel("⇁"), "leftharpoonup": rel("↼"),
	"leftharpoondown": rel("↽"), "rightleftharpoons": rel("⇌"), "leftrightharpoons": rel("⇋"),
	"rightrightarrows": rel("⇉"), "leftleftarrows": rel("⇇"), "rightleftarrows": rel("⇄"),
	"leftrightarrows": rel("⇆"), "twoheadrightarrow": rel("↠"), "twoheadleftarrow": rel("↞"),
	"rightsquigarrow": rel("⇝"), "leadsto": rel("⇝"), "leftrightsquigarrow": rel("↭"),
	"curvearrowright": rel("↷"), "curvearrowleft": rel("↶"), "circlearrowright": rel("↻"),
	"circlearrowleft": rel("↺"), "Lsh": rel("↰"), "Rsh": rel("↱"), "nrightarrow": rel("↛"),
	"nleftarrow": rel("↚"), "nRightarrow": rel("⇏"), "nLeftarrow": rel("⇍"),
	"nLeftrightarrow": rel("⇎"), "nleftrightarrow": rel("↮"), "dashrightarrow": rel("⇢"),
	"dashleftarrow": rel("⇠"), "Rrightarrow": rel("⇛"), "Lleftarrow": rel("⇚"),
	"rightarrowtail": rel("↣"), "leftarrowtail": rel("↢"), "restriction": rel("↾"),

	// Delimiters.
	"{": opening("{"), "}": closing("}"), "lbrace": opening("{"), "rbrace": closing("}"),
	"lbrack": opening("["), "rbrack": closing("]"), "langle": opening("⟨"), "rangle": closing("⟩"),
	"lfloor": opening("⌊"), "rfloor": closing("⌋"), "lceil": opening("⌈"), "rceil": closing("⌉"),
	"lvert": opening("|"), "rvert": closing("|"), "lVert": opening("‖"), "rVert": closing("‖"),
	"llbracket": opening("⟦"), "rrbracket": closing("⟧"), "lgroup": opening("⟮"), "rgroup": closing("⟯"),
	"ulcorner": opening("⌜"), "urcorner": closing("⌝"), "llcorner": opening("⌞"), "lrcorner": closing("⌟"),

	// Large operators.
	"sum": lim("∑"), "prod": lim("∏"), "coprod": lim("∐"), "bigcup": lim("⋃"),
	"bigcap": lim("⋂"), "bigoplus": lim("⨁"), "bigotimes": lim("⨂"), "bigodot": lim("⨀"),
	"biguplus": lim("⨄"), "bigsqcup": lim("⨆"), "bigvee": lim("⋁"), "bigwedge": lim("⋀"),
	"int": op("∫"), "iint": op("∬"), "iiint": op("∭"), "iiiint": op("⨌"),
	"oint": op("∮"), "oiint": op("∯"), "oiiint": op("∰"), "intop": op("∫"),
	"smallint": op("∫"),

	// Function names.
	"sin": op("sin"), "cos": op("cos"), "tan": op("tan"), "cot": op("cot"),
	"sec": op("sec"), "csc": op("csc"), "arcsin": op("arcsin"), "arccos": op("arccos"),
	"arctan": op("arctan"), "arccot": op("arccot"), "sinh": op("sinh"), "cosh": op("cosh"),
	"tanh": op("tanh"), "coth": op("coth"), "sech": op("sech"), "csch": op("csch"),
	"arsinh": op("arsinh"), "arcosh": op("arcosh"), "artanh": op("artanh"),
	"log": op("log"), "ln": op("ln"), "lg": op("lg"), "exp": op("exp"),
	"arg": op("arg"), "deg": op("deg"), "dim": op("dim"), "hom": op("hom"),
	"ker": op("ker"), "sgn": op("sgn"), "tr": op("tr"), "Tr": op("Tr"),
	"rank": op("rank"), "span": op("span"), "erf": op("erf"), "Var": op("Var"),
	"Cov": op("Cov"), "diag": op("diag"), "id": op("id"), "im": op("im"),
	"det": lim("det"), "gcd": lim("gcd"), "lcm": lim("lcm"), "Pr": lim("Pr"),
	"max": lim("max"), "min": lim("min"), "sup": lim("sup"), "inf": lim("inf"),
	"lim": lim("lim"), "liminf": lim("lim inf"), "limsup": lim("lim sup"),
	"argmax": lim("argmax"), "argmin": lim("argmin"), "injlim": lim("inj lim"),
	"projlim": lim("proj lim"), "varliminf": lim("lim inf"), "varlimsup": lim("lim sup"),
}

// spaces maps a spacing command to the cells it is set as. A terminal cell is
// wider than any of TeX's small spaces, so those take one cell or none.
var spaces = map[string]int{
	",": 1, ":": 1, ">": 1, ";": 1, " ": 1, "thinspace": 1, "medspace": 1,
	"thickspace": 1, "enspace": 1, "space": 1, "nobreakspace": 1, "quad": 2,
	"qquad": 4, "!": 0, "negthinspace": 0, "negmedspace": 0, "negthickspace": 0,
}

// ignored are commands with no visible output and no argument.
var ignored = map[string]bool{
	"displaystyle": true, "textstyle": true, "scriptstyle": true,
	"scriptscriptstyle": true, "nonumber": true, "notag": true, "mathstrut": true,
	"strut": true, "nobreak": true, "allowbreak": true, "hline": true,
	"hfill": true, "centering": true, "relax": true, "limits": true,
	"nolimits": true, "bf": true, "rm": true, "it": true, "cal": true,
	"sf": true, "tt": true, "small": true, "large": true, "Large": true,
	"normalsize": true, "footnotesize": true, "tiny": true, "huge": true,
	"Huge": true, "LARGE": true, "boldmath": true, "unboldmath": true,
	"protect": true,
}

// delimiters maps what may follow \left, \right or \big to its glyph.
var delimiters = map[string]string{
	"(": "(", ")": ")", "[": "[", "]": "]", "|": "|", "/": "/", ".": "",
	"<": "⟨", ">": "⟩", "\\{": "{", "\\}": "}", "\\|": "‖", "\\lbrace": "{",
	"\\rbrace": "}", "\\langle": "⟨", "\\rangle": "⟩", "\\lvert": "|",
	"\\rvert": "|", "\\vert": "|", "\\lVert": "‖", "\\rVert": "‖", "\\Vert": "‖",
	"\\lfloor": "⌊", "\\rfloor": "⌋", "\\lceil": "⌈", "\\rceil": "⌉",
	"\\lbrack": "[", "\\rbrack": "]", "\\backslash": "\\", "\\uparrow": "↑",
	"\\downarrow": "↓", "\\updownarrow": "↕", "\\Uparrow": "⇑", "\\Downarrow": "⇓",
	"\\llbracket": "⟦", "\\rrbracket": "⟧", "\\lgroup": "⟮", "\\rgroup": "⟯",
	"\\mid": "|",
}

// accents maps an accent command to the combining mark it adds, and whether
// the mark goes over every character of its argument or only the last.
var accents = map[string]struct {
	mark rune
	each bool
}{
	"hat": {'̂', false}, "widehat": {'̂', false}, "check": {'̌', false},
	"widecheck": {'̌', false}, "tilde": {'̃', false}, "widetilde": {'̃', false},
	"acute": {'́', false}, "grave": {'̀', false}, "dot": {'̇', false},
	"ddot": {'̈', false}, "dddot": {'⃛', false}, "breve": {'̆', false},
	"bar": {'̄', false}, "vec": {'⃗', false}, "mathring": {'̊', false},
	"overline": {'̅', true}, "underline": {'̲', true}, "underbar": {'̲', true},
	"overrightarrow": {'⃗', false}, "overleftarrow": {'⃖', false},
	"overleftrightarrow": {'⃡', false}, "cancel": {'̶', true},
	"bcancel": {'̶', true}, "xcancel": {'̶', true}, "sout": {'̶', true},
	"st": {'̶', true},
}

// negations maps a symbol to its negated form, for \not.
var negations = map[string]string{
	"=": "≠", "<": "≮", ">": "≯", "∈": "∉", "∋": "∌", "⊂": "⊄", "⊃": "⊅",
	"⊆": "⊈", "⊇": "⊉", "≡": "≢", "∼": "≁", "≈": "≉", "≃": "≄", "≅": "≇",
	"≤": "≰", "≥": "≱", "∃": "∄", "|": "∤", "∣": "∤", "∥": "∦", "≺": "⊀",
	"≻": "⊁", "⊢": "⊬", "⊨": "⊭", "→": "↛", "←": "↚", "↔": "↮", "⇒": "⇏",
	"⇐": "⇍", "⇔": "⇎",
}

// charClasses gives the characters typed directly in math their class. A
// letter or digit, and anything not listed, is ordinary.
var charClasses = map[rune]class{
	'+': clsBin, '-': clsBin, '*': clsBin, '=': clsRel, '<': clsRel, '>': clsRel,
	'(': clsOpen, '[': clsOpen, ')': clsClose, ']': clsClose, ',': clsPunct,
	';': clsPunct, ':': clsPunct, '!': clsClose, '?': clsClose,
}

// mathChars swaps an ASCII character for the glyph it is set as in math.
var mathChars = map[rune]string{'-': "−", '*': "∗", '\'': "′", '`': "‵"}

func init() {
	// Unicode typed straight into a formula spaces like the command for it.
	for _, s := range symbols {
		r := []rune(s.text)
		if len(r) != 1 {
			continue
		}
		// Delimiters stay out: | is \lvert and \rvert both.
		if _, ok := charClasses[r[0]]; !ok && (s.cls == clsBin || s.cls == clsRel || s.cls == clsPunct) {
			charClasses[r[0]] = s.cls
		}
	}
}

var superscripts = map[rune]rune{
	'0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴', '5': '⁵', '6': '⁶', '7': '⁷',
	'8': '⁸', '9': '⁹', '+': '⁺', '-': '⁻', '−': '⁻', '=': '⁼', '(': '⁽', ')': '⁾',
	'a': 'ᵃ', 'b': 'ᵇ', 'c': 'ᶜ', 'd': 'ᵈ', 'e': 'ᵉ', 'f': 'ᶠ', 'g': 'ᵍ', 'h': 'ʰ',
	'i': 'ⁱ', 'j': 'ʲ', 'k': 'ᵏ', 'l': 'ˡ', 'm': 'ᵐ', 'n': 'ⁿ', 'o': 'ᵒ', 'p': 'ᵖ',
	'r': 'ʳ', 's': 'ˢ', 't': 'ᵗ', 'u': 'ᵘ', 'v': 'ᵛ', 'w': 'ʷ', 'x': 'ˣ', 'y': 'ʸ',
	'z': 'ᶻ', 'A': 'ᴬ', 'B': 'ᴮ', 'D': 'ᴰ', 'E': 'ᴱ', 'G': 'ᴳ', 'H': 'ᴴ', 'I': 'ᴵ',
	'J': 'ᴶ', 'K': 'ᴷ', 'L': 'ᴸ', 'M': 'ᴹ', 'N': 'ᴺ', 'O': 'ᴼ', 'P': 'ᴾ', 'R': 'ᴿ',
	'T': 'ᵀ', 'U': 'ᵁ', 'V': 'ⱽ', 'W': 'ᵂ', 'α': 'ᵅ', 'β': 'ᵝ', 'γ': 'ᵞ', 'δ': 'ᵟ',
	'ε': 'ᵋ', 'θ': 'ᶿ', 'ι': 'ᶥ', 'φ': 'ᵠ', 'ϕ': 'ᵠ', 'χ': 'ᵡ',
	// These read as raised already.
	'′': '′', '″': '″', '‴': '‴', '*': '*', '∗': '*', '†': '†', '‡': '‡', '∘': '°', '°': '°',
}

var subscripts = map[rune]rune{
	'0': '₀', '1': '₁', '2': '₂', '3': '₃', '4': '₄', '5': '₅', '6': '₆', '7': '₇',
	'8': '₈', '9': '₉', '+': '₊', '-': '₋', '−': '₋', '=': '₌', '(': '₍', ')': '₎',
	'a': 'ₐ', 'e': 'ₑ', 'h': 'ₕ', 'i': 'ᵢ', 'j': 'ⱼ', 'k': 'ₖ', 'l': 'ₗ', 'm': 'ₘ',
	'n': 'ₙ', 'o': 'ₒ', 'p': 'ₚ', 'r': 'ᵣ', 's': 'ₛ', 't': 'ₜ', 'u': 'ᵤ', 'v': 'ᵥ',
	'x': 'ₓ', 'β': 'ᵦ', 'γ': 'ᵧ', 'ρ': 'ᵨ', 'φ': 'ᵩ', 'ϕ': 'ᵩ', 'χ': 'ᵪ',
}

// fonts maps an alphabet command to its Unicode letters: the code points of
// capital A, small a and the digit 0, with the letters Unicode placed earlier
// in the Letterlike Symbols block. A zero start leaves that range as it is.
type alphabet struct {
	upper, lower, digit rune
	holes               map[rune]rune
}

var fonts = map[string]alphabet{
	"bb": {0x1D538, 0x1D552, 0x1D7D8, map[rune]rune{
		'C': 'ℂ', 'H': 'ℍ', 'N': 'ℕ', 'P': 'ℙ', 'Q': 'ℚ', 'R': 'ℝ', 'Z': 'ℤ',
	}},
	"cal": {0x1D49C, 0x1D4B6, 0, map[rune]rune{
		'B': 'ℬ', 'E': 'ℰ', 'F': 'ℱ', 'H': 'ℋ', 'I': 'ℐ', 'L': 'ℒ', 'M': 'ℳ', 'R': 'ℛ',
		'e': 'ℯ', 'g': 'ℊ', 'o': 'ℴ',
	}},
	"frak": {0x1D504, 0x1D51E, 0, map[rune]rune{
		'C': 'ℭ', 'H': 'ℌ', 'I': 'ℑ', 'R': 'ℜ', 'Z': 'ℨ',
	}},
	"bf": {0x1D400, 0x1D41A, 0x1D7CE, nil},
}

// fontCommands maps a command to the alphabet it selects; "" is upright text
// with no alphabet of its own.
var fontCommands = map[string]string{
	"mathbb": "bb", "Bbb": "bb", "mathds": "bb", "mathcal": "cal", "mathscr": "cal",
	"mathfrak": "frak", "mathbf": "bf", "boldsymbol": "bf", "bm": "bf", "pmb": "bf",
	"mathrm": "", "mathit": "", "mathsf": "", "mathtt": "", "mathnormal": "",
	"overbrace":  "",
	"underbrace": "", "operatorname": "", "hphantom": "",
}

// textCommands read their argument as text: its spaces count.
var textCommands = map[string]string{
	"text": "", "textrm": "", "textnormal": "", "textup": "", "textit": "",
	"textsl": "", "textsf": "", "texttt": "", "emph": "", "mbox": "",
	"hbox": "", "textmd": "", "textbf": "bf", "textsc": "",
}

func (a alphabet) apply(r rune) rune {
	if h, ok := a.holes[r]; ok {
		return h
	}
	switch {
	case r >= 'A' && r <= 'Z' && a.upper != 0:
		return a.upper + r - 'A'
	case r >= 'a' && r <= 'z' && a.lower != 0:
		return a.lower + r - 'a'
	case r >= '0' && r <= '9' && a.digit != 0:
		return a.digit + r - '0'
	}

	return r
}

// vulgar maps a fraction of two small numbers to its single glyph.
var vulgar = map[string]string{
	"1/2": "½", "1/3": "⅓", "2/3": "⅔", "1/4": "¼", "3/4": "¾", "1/5": "⅕",
	"2/5": "⅖", "3/5": "⅗", "4/5": "⅘", "1/6": "⅙", "5/6": "⅚", "1/7": "⅐",
	"1/8": "⅛", "3/8": "⅜", "5/8": "⅝", "7/8": "⅞", "1/9": "⅑", "1/10": "⅒",
}
