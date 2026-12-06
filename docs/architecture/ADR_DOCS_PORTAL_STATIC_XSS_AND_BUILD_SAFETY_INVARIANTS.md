# ADR: Docs Portal Static XSS, Mermaid Sandbox, and Build-Directory Safety Invariants

## Status

Accepted

## Context

The ZQK Core documentation portal (`https://docs.zqk.dev`) is compiled directly from repository Markdown sources and deployed on every release cut via `scripts/open-core/docs-portal/`. Because the portal renders untrusted or contributor-supplied Markdown, titles, snippets, and Mermaid diagrams into static HTML and executes client-side search JavaScript, security defects in either the static build pipeline or browser templates can introduce:

1. **Client-Side DOM XSS (`search.js.template`):** Interpolating search index fields (`path`, `title`, `category`, `snippet`) into `resultsDiv.innerHTML` allows arbitrary HTML or script injection if any indexed document contains markup or unsafe URI schemes (`javascript:`, `data:`, `vbscript:`, or protocol-relative `//`).
2. **Permissive Mermaid Rendering (`page.html.template`, `index.html.template`):** Initializing Mermaid with `securityLevel: 'loose'` disables HTML sanitization inside rendered diagrams, allowing embedded `<script>` or inline event handlers in Markdown diagram blocks.
3. **Unescaped Build-Time Attribute & Script Interpolation (`generate_docs_portal.py`):** Injecting unescaped `html_rel`, `clean_md_rel`, or redirect paths into HTML attributes (`href`, `content`) or inline `<script>` string literals enables attribute or script-tag breakout.
4. **Destructive Build-Directory Deletion & Token Leakage (`generate_docs_portal.py`, `deploy-docs-portal.sh`):** Calling `shutil.rmtree(target_dir)` or `rm -rf "${BUILD_DIR}"` without protected-path ancestor checks can wipe `/`, `$HOME`, or the repository root when misconfigured; logging raw git push output without redacting `DOCS_PAT`/`GITHUB_TOKEN` can leak deployment credentials in CI logs.

## Decision

All static documentation portal generators, HTML/JS templates, and deployment scripts under `scripts/open-core/docs-portal/` MUST enforce four fail-closed invariants:

```mermaid
flowchart LR
    A["Markdown & Index Sources"] --> B["Build-Time Escaping (html.escape + json.dumps)"]
    B --> C["Target Dir Ancestor Guard (_assert_safe_target_dir)"]
    C --> D["Static HTML Templates (Mermaid securityLevel: strict)"]
    D --> E["Client Search DOM API (createElement + textContent + isSafeRelativeHref)"]
    E --> F["Deploy Script (Token Redaction + BUILD_DIR Guard)"]
```

### 1. Zero `innerHTML` in Client Search (`search.js.template`)
- Search result rendering MUST construct DOM nodes exclusively via `document.createElement`, `textContent`, `DocumentFragment`, and `replaceChildren`.
- Every link target MUST pass `isSafeRelativeHref` rejecting `javascript:`, `data:`, `vbscript:`, and protocol-relative `//` URLs before assigning `href`.

### 2. Strict Mermaid Sanitization (`page.html.template`, `index.html.template`)
- All `mermaid.initialize(...)` calls MUST set `securityLevel: 'strict'`.
- `securityLevel: 'loose'` is prohibited in all public documentation templates.

### 3. Escaped HTML Attributes & JSON-Encoded Script Literals (`generate_docs_portal.py`)
- All generated `href`, `title`, `content`, and canonical URL attributes MUST be escaped with `html.escape(value, quote=True)`.
- Any path interpolated into inline `<script>` blocks (such as canonical alias redirects) MUST be serialized with `json.dumps(value).replace("<", "\\u003c")` rather than manual quote interpolation.

### 4. Protected-Path Deletion Guards & Credential Redaction (`generate_docs_portal.py`, `deploy-docs-portal.sh`)
- Before invoking `shutil.rmtree(target_dir)` or `rm -rf "${BUILD_DIR}"`, scripts MUST resolve canonical paths and fail closed if the target is empty, `/`, `$HOME`, the repository root, or any ancestor of the repository root.
- Deployment scripts MUST redact `DOCS_PAT` and `GITHUB_TOKEN` from stdout/stderr before logging git remote errors.

## Consequences

- **Positive:** Eliminates DOM XSS, Mermaid script injection, attribute breakout, accidental repository/home deletion, and CI token exposure across the public documentation surface.
- **Trade-off:** Interactive Mermaid click callbacks requiring `securityLevel: 'loose'` are disallowed; diagrams remain pure declarative SVGs.

## Verification

- `node --check scripts/open-core/docs-portal/assets/search.js.template`
- `python3 -m py_compile scripts/open-core/docs-portal/generate_docs_portal.py`
- `bash -n scripts/open-core/docs-portal/deploy-docs-portal.sh`
- `grep -n "securityLevel: 'strict'" scripts/open-core/docs-portal/assets/page.html.template scripts/open-core/docs-portal/assets/index.html.template`
