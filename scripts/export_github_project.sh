#!/usr/bin/env bash
set -euo pipefail

# Bootstrap Virtual Office Spatial OS v1 Kanban labels, milestones, and 34 issues on GitHub.
# Safe by default: pass --dry-run to inspect operations with zero network writes.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SEED_FILE="${ROOT}/kanban/exports/github_seed.json"
DRY_RUN=false
REPO=""

usage() {
  cat <<EOF
Usage: $(basename "$0") [--dry-run] [--repo owner/name]

Options:
  --dry-run           Validate github_seed.json and print planned gh actions (no network calls)
  --repo owner/name   Target GitHub repository (required when not using --dry-run)
  -h, --help          Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dry-run)
      DRY_RUN=true
      shift
      ;;
    --repo)
      REPO="${2:-}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [[ ! -f "$SEED_FILE" ]]; then
  echo "Seed file not found: $SEED_FILE (run scripts/generate_views.py first)" >&2
  exit 1
fi

jq -e '.labels and .milestones and .issues' "$SEED_FILE" >/dev/null

LABEL_COUNT=$(jq '.labels | length' "$SEED_FILE")
MS_COUNT=$(jq '.milestones | length' "$SEED_FILE")
ISSUE_COUNT=$(jq '.issues | length' "$SEED_FILE")

if [[ "$DRY_RUN" == true ]]; then
  TARGET_REPO="${REPO:-<owner/repo>}"
  echo "[DRY-RUN] Validated ${SEED_FILE}"
  echo "[DRY-RUN] Target repo: ${TARGET_REPO}"
  echo "[DRY-RUN] Would create ${LABEL_COUNT} labels:"
  jq -r '.labels[] | "  - \(.name) (#\(.color))"' "$SEED_FILE"
  echo "[DRY-RUN] Would create ${MS_COUNT} milestones:"
  jq -r '.milestones[] | "  - \(.title)"' "$SEED_FILE"
  echo "[DRY-RUN] Would create ${ISSUE_COUNT} issues (in milestone order):"
  jq -r '.issues[] | "  - \(.title) [\(.milestone_id)] deps=\(.depends_on | join(","))"' "$SEED_FILE"
  echo "[DRY-RUN] Zero network writes performed."
  exit 0
fi

if [[ -z "$REPO" ]]; then
  echo "Error: --repo owner/name is required when not running with --dry-run" >&2
  exit 1
fi

if ! command -v gh >/dev/null 2>&1; then
  echo "Error: gh CLI not found on PATH" >&2
  exit 1
fi

echo "Checking GitHub auth..."
gh auth status >/dev/null

echo "Creating/updating ${LABEL_COUNT} labels in ${REPO}..."
jq -c '.labels[]' "$SEED_FILE" | while IFS= read -r row; do
  name=$(echo "$row" | jq -r '.name')
  color=$(echo "$row" | jq -r '.color')
  desc=$(echo "$row" | jq -r '.description')
  gh label create "$name" -R "$REPO" --color "$color" --description "$desc" --force
done

echo "Creating ${MS_COUNT} milestones in ${REPO}..."
declare -A MS_TITLE_BY_ID
while IFS= read -r row; do
  mid=$(echo "$row" | jq -r '.id')
  mtitle=$(echo "$row" | jq -r '.title')
  mdesc=$(echo "$row" | jq -r '.description')
  MS_TITLE_BY_ID["$mid"]="$mtitle"
  existing=$(gh api "repos/${REPO}/milestones?state=all&per_page=100" --jq ".[] | select(.title == \"${mtitle}\") | .number" || true)
  if [[ -z "$existing" ]]; then
    gh api -X POST "repos/${REPO}/milestones" -f title="$mtitle" -f description="$mdesc" >/dev/null
    echo "  created milestone: ${mtitle}"
  else
    echo "  milestone exists (#${existing}): ${mtitle}"
  fi
done < <(jq -c '.milestones[]' "$SEED_FILE")

echo "Creating ${ISSUE_COUNT} issues in ${REPO}..."
while IFS= read -r row; do
  title=$(echo "$row" | jq -r '.title')
  mid=$(echo "$row" | jq -r '.milestone_id')
  body=$(echo "$row" | jq -r '.body')
  mtitle="${MS_TITLE_BY_ID[$mid]}"
  label_args=()
  while IFS= read -r lbl; do
    label_args+=(--label "$lbl")
  done < <(echo "$row" | jq -r '.labels[]')

  body_file=$(mktemp)
  printf '%s' "$body" > "$body_file"
  url=$(gh issue create -R "$REPO" --title "$title" --body-file "$body_file" --milestone "$mtitle" "${label_args[@]}")
  rm -f "$body_file"
  echo "  created: ${url}"
done < <(jq -c '.issues[]' "$SEED_FILE")

echo "Done. All ${LABEL_COUNT} labels, ${MS_COUNT} milestones, and ${ISSUE_COUNT} issues seeded in ${REPO}."
