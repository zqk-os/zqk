#!/usr/bin/env bash
# scripts/check-doc-links.sh
set -euo pipefail

BROKEN_LINKS=0
echo "Scanning for broken internal links in documentation..."

# Untracked files excluded by .gitignore are local artifacts, such as generated
# CEF run packages under docs/quality/cef-runs/. They are not part of the
# repository documentation, and copies of tracked documents placed there can
# carry relative links that only resolve at the original location.
IGNORED_FILES=""
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    IGNORED_FILES=$(git ls-files --others --ignored --exclude-standard -- '*.md' | sed 's#^#./#' || true)
fi

while IFS= read -r -d '' file; do
    dir=$(dirname "$file")
    if [ -n "$IGNORED_FILES" ] && printf '%s\n' "$IGNORED_FILES" | grep -Fxq -- "$file"; then
        continue
    fi
    
    LINKS=$(grep -oE '\]\([^)]+\)' "$file" | sed -e 's/^\](//' -e 's/)$//' || true)
    
    while IFS= read -r link; do
        [ -z "$link" ] && continue
        
        # Skip external links, anchors, mailto, and javascript (exact scheme match so e.g. http_guide.md is still validated)
        if [[ "$link" == http://* ]] || [[ "$link" == https://* ]] || [[ "$link" == \#* ]] || [[ "$link" == mailto:* ]] || [[ "$link" == javascript:* ]]; then
            continue
        fi
        
        # Skip non-path strings (code snippets like [T](func(T)), strings with spaces or quotes)
        if [[ "$link" =~ [[:space:]] ]] || [[ "$link" == *'"'* ]] || [[ "$link" == *"("* ]] || [[ "$link" == *")"* ]]; then
            continue
        fi

        # Fail-closed check: forbid javascript:/data: XSS URIs, file:// schemes, and local workstation paths
        link_lower=$(printf '%s' "$link" | tr '[:upper:]' '[:lower:]')
        if [[ "$link_lower" == javascript:* ]] || [[ "$link_lower" == data:* ]] || [[ "$link_lower" == file://* ]] || [[ "$link" == /Users/* ]] || [[ "$link" == /home/* ]] || [[ "$link" == /private/var/* ]]; then
            echo "Illegitimate URI scheme or workstation path found in $file: '$link'"
            BROKEN_LINKS=1
            continue
        fi

        file_path="${link%%#*}"
        [ -z "$file_path" ] && continue

        # Skip runtime state references (.zqk, .gemini) which are gitignored and generated at runtime
        if [[ "$file_path" == *".zqk"* ]] || [[ "$file_path" == *".gemini"* ]]; then
            continue
        fi

        # Skip code tokens or parameter names without slashes or file extensions
        if [[ "$file_path" != *"/"* ]] && [[ "$file_path" != *"."* ]]; then
            if [ ! -e "$dir/$file_path" ] && [ ! -d "$dir/$file_path" ]; then
                continue
            fi
        fi
        
        if [[ "$file_path" == /* ]]; then
            target=".$file_path"
        else
            target="$dir/$file_path"
        fi
        
        if [ ! -e "$target" ] && [ ! -d "$target" ]; then
            # If linking to .html version of a .md file
            if [[ "$file_path" == *.html ]]; then
                md_target="${target%.html}.md"
                if [ -e "$md_target" ] || [ -e "./docs/${file_path%.html}.md" ] || [ -e "./${file_path%.html}.md" ]; then
                    continue
                fi
            fi
            # Root-relative docs fallback
            if [ -e "./docs/$file_path" ] || [ -d "./docs/$file_path" ]; then
                continue
            fi
            # SKU overlay templates have links written relative to their installed destinations:
            # - README.md -> repo root
            # - DOCS_INDEX.md, GETTING_STARTED.md -> docs/
            # - ARCHITECTURE_*.md -> docs/architecture/
            # - COMMUNITY_FIRST_RUN.md -> docs/onboarding/
            if [[ "$dir" == *"sku-overlay"* ]]; then
                if [ -e "./$file_path" ] || [ -d "./$file_path" ] || \
                   [ -e "./docs/$file_path" ] || [ -d "./docs/$file_path" ] || \
                   [ -e "./docs/architecture/$file_path" ] || [ -d "./docs/architecture/$file_path" ] || \
                   [ -e "./docs/onboarding/$file_path" ] || [ -d "./docs/onboarding/$file_path" ]; then
                    continue
                fi
            fi
            echo "Broken link found in $file: '$link' (resolved to $target)"
            BROKEN_LINKS=1
        fi
    done <<< "$LINKS"
done < <(find . -name "*.md" -not -path "*/\.*" -not -path "*/node_modules/*" -not -path "./dist-docs/*" -not -path "./dist-community/*" -not -path "./vendor/*" -print0)

if [ $BROKEN_LINKS -ne 0 ]; then
    echo "Validation failed: Broken internal links found."
    exit 1
else
    echo "Validation passed: All internal links resolve correctly."
    exit 0
fi
