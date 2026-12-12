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

rules_json='[]'
if [ -f "$IGNORE_FILE" ]; then
  rules_lines=$(sed -e 's/#.*//' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' "$IGNORE_FILE" | sed '/^$/d')
  if [ -n "$rules_lines" ]; then
    rules_ndjson=""
    while IFS= read -r line; do
      read -r id mod min_ver extra <<< "$line"
      if [ -n "${extra:-}" ] \
        || [[ ! "$id" =~ ^GO-[0-9]{4}-[0-9]+$ ]] \
        || [ -z "${mod:-}" ] \
        || [[ ! "${min_ver:-}" =~ ^v0\.0\.0-[0-9]{14}-[0-9a-f]{12}$ ]]; then
        echo "Invalid entry in ${IGNORE_FILE}: ${line}" >&2
        exit 2
      fi
      rules_ndjson+=$(jq -cn --arg id "$id" --arg module "$mod" --arg min_version "$min_ver" \
        '{id: $id, module: $module, min_version: $min_version}')$'\n'
    done <<< "$rules_lines"
    rules_json=$(jq -s '.' <<< "$rules_ndjson")
  fi
fi

# Evaluate reachable symbol-level findings; ignore entries only apply when the scanned module
# pseudo-version is at or after the rule's patched pseudo-version.
eval_json=$(jq -s --argjson rules "$rules_json" '
  def pseudo_ts:
    if test("^v0\\.0\\.0-[0-9]{14}-[0-9a-f]{12}$") then split("-")[1] else null end;

  def rule_matches($f):
    .id == $f.osv
    and .module == $f.module
    and (($f.version | pseudo_ts) as $fts | (.min_version | pseudo_ts) as $rts |
      ($fts != null and $rts != null and (($fts > $rts) or ($fts == $rts and $f.version == .min_version))));

  ( [ .[] | select(.SBOM != null) | .SBOM.modules[]? | {(.path): .version} ] | add // {} ) as $sbom |

  [ .[]
    | select(.finding != null)
    | .finding
    | select(((.trace // []) | length) > 0 and (((.trace[0].function // "") | length) > 0))
    | (.trace[0].module // "") as $mod
    | {
        osv: .osv,
        module: $mod,
        version: (if ((.trace[0].version // "") | length) > 0 then .trace[0].version else ($sbom[$mod] // "") end)
      }
  ]
  | unique
  | {
      ignored: [ .[] | select(. as $f | any($rules[]; rule_matches($f))) ],
      unignored: [ .[] | select(. as $f | any($rules[]; rule_matches($f)) | not) ]
    }
' "$tmpfile")

ignored_summary=$(jq -r '.ignored | map("\(.osv) (\(.module)@\(.version))") | join(", ")' <<< "$eval_json")
if [ -n "$ignored_summary" ]; then
  echo "Ignored reachable findings via ${IGNORE_FILE}: ${ignored_summary}"
fi

unignored_lines=$(jq -r '.unignored[] | "\(.osv) (\(.module)@\(.version))"' <<< "$eval_json")
if [ -n "$unignored_lines" ]; then
  echo "Unignored reachable vulnerabilities found:" >&2
  while IFS= read -r item; do
    echo "  ${item}" >&2
  done <<< "$unignored_lines"
  exit 1
fi
