// Whisker Playground. Wrapped in its own
// scope: the site's main.js shares the page and has globals of its own.
(function () {
"use strict";

const editor = document.getElementById("editor");
const output = document.getElementById("output");
const runBtn = document.getElementById("run-btn");
const status = document.getElementById("status");
const examplesSelect = document.getElementById("examples");
const loading = document.getElementById("loading");
const loadingElapsed = document.getElementById("loading-elapsed");
const shareBtn = document.getElementById("share-btn");
const EXAMPLES = window.WHISKER_EXAMPLES || [];
// The page lives at /playground/, beside the wasm.
const WASM_URL = "whisker.wasm";

const NARROW_VIEWPORT = "(max-width: 768px)";

let wasmReady = false;

// Syntax highlighting. The editor is a plain textarea whose text is made
// transparent once this runs; a <pre> behind it holds the same text in colour.
// Both use one font, one padding and no wrapping, so the glyphs line up.
// "let" is reserved (spec: Reserved Words), so it stays a keyword although
// nothing begins with it now: a binding is x := 1, and let x = 1 is refused.
const KEYWORDS = new Set(["let", "fn", "return", "if", "else", "for", "break",
    "continue", "match", "type", "import"]);
const CONSTANTS = new Set(["true", "false"]);
// The built-in types are capitalised (Int, Float, String, Bool, Unit, List,
// Dict, Option, Result), which the "starts with a capital" rule colours.
const TYPES = new Set([]);
const TOKEN = new RegExp([
    "(\\/\\/[^\\n]*|\\/\\*[\\s\\S]*?(?:\\*\\/|$))",       // 1 comment
    "(\"(?:\\\\.|[^\"\\\\\\n])*\"?|'(?:\\\\.|[^'\\\\\\n])*'?)",   // 2 string, or a rune
    "(\\b\\d+(?:\\.\\d+)?\\b)",                               // 3 number
    "([A-Za-z_][A-Za-z0-9_]*)",                                // 4 word
    "(\\|>|=>|>>|<<|\\.\\.|:=|==|!=|<=|>=|&&|\\|\\||[-+*\\/%=<>!|])",    // 5 operator
    "([(){}\\[\\],:.?])"                                         // 6 delimiter (":" alone; ":=" is an operator)
].join("|"), "g");

function escapeHtml(text) {
    return text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

// Words that mean something in one position only (spec: Contextual Keywords).
function isContextualKeyword(word, before, after) {
    switch (word) {
    case "effect": return /^\s+fn\b/.test(after);
    case "requires":
    case "ensures": return /^\s*$/.test(before) && !/^\s*=(?!=)/.test(after);
    case "result": return /^\s*ensures\b/.test(before);
    case "struct": return /\btype\s+\w+(?:\[[^\]]*\])?\s+$/.test(before);
    case "go": return /\bimport\s+$/.test(before);
    }
    return false;
}

function highlight(source) {
    let html = "";
    let last = 0;
    let prevWord = "";
    let m;
    TOKEN.lastIndex = 0;
    while ((m = TOKEN.exec(source)) !== null) {
        html += escapeHtml(source.slice(last, m.index));
        last = m.index + m[0].length;
        const text = escapeHtml(m[0]);
        if (m[1] !== undefined) {
            html += '<span class="hl-cm">' + text + "</span>";
        } else if (m[2] !== undefined) {
            html += '<span class="hl-str">' + text + "</span>";
        } else if (m[3] !== undefined) {
            html += '<span class="hl-num">' + text + "</span>";
        } else if (m[4] !== undefined) {
            const word = m[0];
            const lineStart = source.lastIndexOf("\n", m.index - 1) + 1;
            const before = source.slice(lineStart, m.index);
            const after = source.slice(last, last + 80);
            let cls = "";
            if (KEYWORDS.has(word) || isContextualKeyword(word, before, after)) cls = "hl-kw";
            else if (CONSTANTS.has(word)) cls = "hl-const";
            else if (TYPES.has(word) || /^[A-Z]/.test(word) || prevWord === "type") cls = "hl-type";
            else if (prevWord === "fn" || /^\(/.test(after)) cls = "hl-fn";
            html += cls ? '<span class="' + cls + '">' + text + "</span>" : text;
            prevWord = word;
            continue;
        } else if (m[5] !== undefined) {
            html += '<span class="hl-op">' + text + "</span>";
        } else {
            // A delimiter ends what a word before it said about the next one:
            // in fn(x) the x is a parameter, not the name of the function.
            html += text;
        }
        prevWord = "";
    }
    html += escapeHtml(source.slice(last));
    // A trailing newline would not take up a line in the <pre>, so the last
    // empty line of the textarea would have no counterpart.
    return html + "\n";
}

const highlightLayer = document.querySelector("#highlight code");
const editorWrap = document.getElementById("editor-wrap");

function syncScroll() {
    const pre = highlightLayer.parentElement;
    pre.scrollTop = editor.scrollTop;
    pre.scrollLeft = editor.scrollLeft;
}

function updateHighlight() {
    if (!highlightLayer) return;
    highlightLayer.innerHTML = highlight(editor.value);
    if (editorWrap) editorWrap.classList.add("is-highlighted");
    syncScroll();
}

editor.addEventListener("input", updateHighlight);
editor.addEventListener("scroll", syncScroll);

function setStatus(text, state) {
    status.textContent = text;
    status.className = state ? "is-" + state : "";
}

// On a narrow screen the panels are stacked, so the Output panel can sit
// below the fold. Bring it into view once there is something to read.
function revealOutput() {
    if (!window.matchMedia || !window.matchMedia(NARROW_VIEWPORT).matches) return;
    const panel = output.parentElement;
    if (!panel || typeof panel.scrollIntoView !== "function") return;
    try {
        panel.scrollIntoView({ behavior: "smooth", block: "nearest" });
    } catch (e) {
        panel.scrollIntoView();
    }
}

// The wasm is served gzipped, so response.body yields decompressed bytes while
// content-length reports the compressed size: a byte counter built from those
// two numbers would be wrong. Reading the stream would also give up streaming
// compilation. So the indicator is honest and indeterminate, and only the
// elapsed seconds are counted.
function startElapsedTicker() {
    const started = Date.now();
    return window.setInterval(() => {
        if (!loadingElapsed) return;
        const seconds = Math.round((Date.now() - started) / 1000);
        if (seconds < 3) return;
        loadingElapsed.textContent = "Still downloading — " + seconds + "s so far.";
    }, 1000);
}

async function instantiateWasm(go) {
    const response = await fetch(WASM_URL);
    if (!response.ok) {
        throw new Error("HTTP " + response.status + " while fetching " + WASM_URL);
    }
    const contentType = response.headers.get("content-type") || "";
    if (typeof WebAssembly.instantiateStreaming === "function" &&
        contentType.indexOf("application/wasm") !== -1) {
        try {
            return await WebAssembly.instantiateStreaming(response, go.importObject);
        } catch (err) {
            // The body is spent; fall through to a fresh, non-streaming fetch.
            console.warn("Streaming instantiation failed, retrying without it:", err);
        }
    } else {
        const bytes = await response.arrayBuffer();
        return WebAssembly.instantiate(bytes, go.importObject);
    }
    const retry = await fetch(WASM_URL);
    if (!retry.ok) {
        throw new Error("HTTP " + retry.status + " while fetching " + WASM_URL);
    }
    return WebAssembly.instantiate(await retry.arrayBuffer(), go.importObject);
}

async function loadWasm() {
    const ticker = startElapsedTicker();
    try {
        // Inside the try: if wasm_exec.js failed to load, Go is undefined and
        // the reader should get the error below, not a page stuck loading.
        const go = new Go();
        const result = await instantiateWasm(go);
        go.run(result.instance);
        wasmReady = true;
        runBtn.disabled = false;
        setStatus("Ready", "ready");
    } catch (err) {
        setStatus("Compiler failed to load", "error");
        output.textContent =
            "Failed to load the compiler (" + err.message + ").\n\n" +
            "The playground needs to download a WebAssembly build of the compiler. " +
            "Check your connection and reload the page.";
        output.className = "error";
    } finally {
        window.clearInterval(ticker);
        if (loading) loading.hidden = true;
    }
}

function run() {
    if (!wasmReady) {
        if (loading && !loading.hidden) {
            setStatus("Still downloading the compiler...", "busy");
        }
        return;
    }
    if (typeof runWhisker !== "function") {
        output.textContent = "WASM not properly initialized";
        output.className = "error";
        return;
    }

    const source = editor.value;
    if (!source.trim()) {
        output.textContent = "";
        output.className = "";
        return;
    }

    setStatus("Running...", "busy");

    setTimeout(() => {
        try {
            const jsonResult = runWhisker(source);
            const result = JSON.parse(jsonResult);

            if (result.error) {
                output.textContent = result.output
                    ? result.output + "\n--- Error ---\n" + result.error
                    : result.error;
                output.className = result.output ? "" : "error";
            } else {
                output.textContent = result.output || "(no output)";
                output.className = "";
            }
        } catch (err) {
            output.textContent = "Internal error: " + err.message;
            output.className = "error";
        }

        setStatus("Ready", "ready");
        revealOutput();
    }, 10);
}

runBtn.addEventListener("click", run);

document.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
        e.preventDefault();
        run();
    }
});

// Tab indents in the editor. Shift+Tab moves focus back as usual, and after
// Escape the next Tab moves focus on instead of indenting, so the editor is
// never a keyboard trap.
let tabLeaves = false;
editor.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
        tabLeaves = true;
        return;
    }
    if (e.key === "Tab" && !e.shiftKey && !tabLeaves) {
        e.preventDefault();
        document.execCommand("insertText", false, "    ");
        return;
    }
    tabLeaves = false;
});
editor.addEventListener("blur", () => { tabLeaves = false; });

// Populate examples dropdown
EXAMPLES.forEach((ex) => {
    const opt = document.createElement("option");
    opt.value = ex.name;
    opt.textContent = ex.name;
    examplesSelect.appendChild(opt);
});

examplesSelect.addEventListener("change", () => {
    const name = examplesSelect.value;
    if (!name) return;
    const ex = EXAMPLES.find((e) => e.name === name);
    if (ex) {
        editor.value = ex.code;
        updateHighlight();
        output.textContent = "";
        output.className = "";
    }
});

// Load code from URL hash or set default example
function loadFromHash() {
    var hash = location.hash;
    if (hash && hash.indexOf('#code=') === 0) {
        try {
            var encoded = hash.substring(6);
            var code = decodeURIComponent(escape(atob(encoded)));
            editor.value = code;
            updateHighlight();
            return true;
        } catch (e) {
            // Fall through to default
        }
    }
    return false;
}

if (!loadFromHash()) {
    if (EXAMPLES.length > 0) {
        editor.value = EXAMPLES[0].code;
    }
    updateHighlight();
}

window.addEventListener("hashchange", loadFromHash);

// Copy a link that opens the playground with the current code.
if (shareBtn) {
    shareBtn.addEventListener("click", () => {
        const encoded = btoa(unescape(encodeURIComponent(editor.value)));
        const url = location.origin + location.pathname + "#code=" + encoded;
        history.replaceState(null, "", "#code=" + encoded);
        const done = () => setStatus("Link copied", "ready");
        if (navigator.clipboard && navigator.clipboard.writeText) {
            navigator.clipboard.writeText(url).then(done, () => setStatus("Link is in the address bar", "ready"));
        } else {
            setStatus("Link is in the address bar", "ready");
        }
    });
}

loadWasm();
})();
