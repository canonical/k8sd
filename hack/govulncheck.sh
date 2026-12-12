#!/usr/bin/env bash
set -euo pipefail

IGNORE_FILE="${1:-.govulncheckignore}"
tmpfile=$(mktemp)
trap 'rm -f "$tmpfile"' EXIT

# Exit code 3 only indicates findings exist before ignore-list filtering.
rc=0
govulncheck -format json ./... > "$tmpfile" || rc=$?
if [ "$rc" -ne 0 ] && [ "$rc" -ne 3 ]; then
  exit "$rc"
fi

# Print standard verbose report; allow exit code 3 for the same reason.
rc=0
govulncheck -mode convert -show verbose < "$tmpfile" || rc=$?
if [ "$rc" -ne 0 ] && [ "$rc" -ne 3 ]; then
  exit "$rc"
fi

ignored_json='[]'
if [ -f "$IGNORE_FILE" ]; then
  ignored_lines=$(sed -e 's/#.*//' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' "$IGNORE_FILE" | sed '/^$/d')
  if [ -n "$ignored_lines" ]; then
    while IFS= read -r entry; do
      if [[ ! "$entry" =~ ^GO-[0-9]{4}-[0-9]+$ ]]; then
        echo "Invalid entry in ${IGNORE_FILE}: ${entry}" >&2
        exit 2
      fi
    done <<< "$ignored_lines"
    ignored_json=$(jq -R -s 'split("\n") | map(select(length > 0))' <<< "$ignored_lines")
  fi
fi

# Match govulncheck's default exit-3 semantics: reachable symbol-level findings only.
reachable_json=$(jq -s '
  [ .[]
    | select(.finding != null)
    | .finding
    | select(((.trace // []) | length) > 0 and (((.trace[0].function // "") | length) > 0))
    | .osv
  ] | unique
' "$tmpfile")

ignored_found=$(jq -r --argjson ign "$ignored_json" '
  map(select(. as $id | $ign | index($id) != null)) | join(", ")
' <<< "$reachable_json")

if [ -n "$ignored_found" ]; then
  echo "Ignored reachable findings via ${IGNORE_FILE}: ${ignored_found}"
fi

unignored=$(jq -r --argjson ign "$ignored_json" '
  map(select(. as $id | $ign | index($id) == null)) | .[]
' <<< "$reachable_json")

if [ -n "$unignored" ]; then
  echo "Unignored reachable vulnerabilities found:" >&2
  while IFS= read -r id; do
    echo "  ${id}" >&2
  done <<< "$unignored"
  exit 1
fi
