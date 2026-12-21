#!/usr/bin/env bash
set -euo pipefail

# Bootstrap or update Cyber Office Spatial OS v1 Kanban labels, milestones, and 34 issues on GitHub.
# Safe by default: pass --dry-run to inspect operations with zero network writes.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SEED_FILE="${ROOT}/kanban/exports/github_seed.json"
DRY_RUN=false
UPDATE_EXISTING=false
REPO=""

usage() {
  cat <<EOF
Usage: $(basename "$0") [--dry-run] [--update] [--repo owner/name]

Options:
  --dry-run           Validate github_seed.json and print planned gh actions (no network calls)
  --update            Patch existing matching issues ([VO-XXX]/[CO-XXX]) in place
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
    --update)
      UPDATE_EXISTING=true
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

echo "Creating/updating ${LABEL_COUNT} labels in ${REPO} via REST..."
declare -A EXISTING_LABELS
while IFS= read -r existing_name; do
  [[ -n "$existing_name" ]] && EXISTING_LABELS["$existing_name"]=1
done < <(gh api "repos/${REPO}/labels?per_page=100" --paginate --jq '.[].name')

if [[ -n "${EXISTING_LABELS[virtual-office-v1]:-}" && -z "${EXISTING_LABELS[cyber-office-v1]:-}" ]]; then
  jq -n '{new_name: "cyber-office-v1", color: "1D76DB", description: "Cyber Office Spatial OS v1 scope"}' \
    | gh api -X PATCH "repos/${REPO}/labels/virtual-office-v1" --input - >/dev/null
  unset 'EXISTING_LABELS[virtual-office-v1]'
  EXISTING_LABELS["cyber-office-v1"]=1
  echo "  renamed label: virtual-office-v1 -> cyber-office-v1"
fi

while IFS= read -r row; do
  name=$(echo "$row" | jq -r '.name')
  color=$(echo "$row" | jq -r '.color')
  desc=$(echo "$row" | jq -r '.description')
  if [[ ${#desc} -gt 100 ]]; then
    desc="${desc:0:97}..."
  fi
  if [[ -n "${EXISTING_LABELS[$name]:-}" ]]; then
    encoded_name=$(jq -rn --arg v "$name" '$v | @uri')
    jq -n --arg new_name "$name" --arg color "$color" --arg description "$desc" \
      '{new_name: $new_name, color: $color, description: $description}' \
      | gh api -X PATCH "repos/${REPO}/labels/${encoded_name}" --input - >/dev/null
    echo "  updated label: ${name}"
  else
    jq -n --arg name "$name" --arg color "$color" --arg description "$desc" \
      '{name: $name, color: $color, description: $description}' \
      | gh api -X POST "repos/${REPO}/labels" --input - >/dev/null
    EXISTING_LABELS["$name"]=1
    echo "  created label: ${name}"
  fi
done < <(jq -c '.labels[]' "$SEED_FILE")

echo "Creating ${MS_COUNT} milestones in ${REPO} via REST..."
declare -A EXISTING_MILESTONES
while IFS=$'\t' read -r ms_num ms_title; do
  [[ -n "$ms_num" ]] && EXISTING_MILESTONES["$ms_title"]="$ms_num"
done < <(gh api "repos/${REPO}/milestones?state=all&per_page=100" --paginate --jq '.[] | "\(.number)\t\(.title)"')

declare -A MS_NUM_BY_ID
while IFS= read -r row; do
  mid=$(echo "$row" | jq -r '.id')
  mtitle=$(echo "$row" | jq -r '.title')
  mdesc=$(echo "$row" | jq -r '.description')
  if [[ -n "${EXISTING_MILESTONES[$mtitle]:-}" ]]; then
    ms_num="${EXISTING_MILESTONES[$mtitle]}"
    echo "  milestone exists (#${ms_num}): ${mtitle}"
  else
    ms_num=$(jq -n --arg title "$mtitle" --arg description "$mdesc" \
      '{title: $title, description: $description}' \
      | gh api -X POST "repos/${REPO}/milestones" --input - --jq '.number')
    EXISTING_MILESTONES["$mtitle"]="$ms_num"
    echo "  created milestone (#${ms_num}): ${mtitle}"
  fi
  MS_NUM_BY_ID["$mid"]="$ms_num"
done < <(jq -c '.milestones[]' "$SEED_FILE")

echo "Creating/updating ${ISSUE_COUNT} issues in ${REPO} via REST..."
declare -A ISSUE_NUM_BY_SLOT
declare -A ISSUE_TITLE_BY_SLOT
while IFS=$'\t' read -r iss_num existing_title; do
  [[ -z "$iss_num" ]] && continue
  if [[ "$existing_title" =~ ^\[(VO|CO)-([0-9]{3})\] ]]; then
    slot="${BASH_REMATCH[2]}"
    ISSUE_NUM_BY_SLOT["$slot"]="$iss_num"
    ISSUE_TITLE_BY_SLOT["$slot"]="$existing_title"
  fi
done < <(gh api "repos/${REPO}/issues?state=all&per_page=100" --paginate --jq '.[] | select(.pull_request == null) | "\(.number)\t\(.title)"')

while IFS= read -r row; do
  id=$(echo "$row" | jq -r '.id')
  title=$(echo "$row" | jq -r '.title')
  mid=$(echo "$row" | jq -r '.milestone_id')
  body=$(echo "$row" | jq -r '.body')
  labels_json=$(echo "$row" | jq -c '.labels')
  ms_num="${MS_NUM_BY_ID[$mid]}"
  slot="${id#*-}"

  payload=$(jq -n \
    --arg title "$title" \
    --arg body "$body" \
    --argjson milestone "$ms_num" \
    --argjson labels "$labels_json" \
    '{title: $title, body: $body, milestone: $milestone, labels: $labels}')

  if [[ -n "${ISSUE_NUM_BY_SLOT[$slot]:-}" ]]; then
    iss_num="${ISSUE_NUM_BY_SLOT[$slot]}"
    if [[ "$UPDATE_EXISTING" == true || "${ISSUE_TITLE_BY_SLOT[$slot]}" != "$title" ]]; then
      if ! url=$(printf '%s' "$payload" | gh api -X PATCH "repos/${REPO}/issues/${iss_num}" --input - --jq '.html_url' 2>&1); then
        if [[ "$url" == *"403"* || "$url" == *"secondary rate limit"* ]]; then
          echo "  rate-limit hint for #${iss_num} ${title}; retrying in 5s..." >&2
          sleep 5
          url=$(printf '%s' "$payload" | gh api -X PATCH "repos/${REPO}/issues/${iss_num}" --input - --jq '.html_url')
        else
          echo "  failed updating #${iss_num} ${title}: ${url}" >&2
          exit 1
        fi
      fi
      ISSUE_TITLE_BY_SLOT["$slot"]="$title"
      echo "  updated (#${iss_num}): ${url}"
      sleep 0.35
    else
      echo "  exists (#${iss_num}): ${title}"
    fi
    continue
  fi

  if ! url=$(printf '%s' "$payload" | gh api -X POST "repos/${REPO}/issues" --input - --jq '.html_url' 2>&1); then
    if [[ "$url" == *"403"* || "$url" == *"secondary rate limit"* ]]; then
      echo "  rate-limit hint for ${title}; retrying in 5s..." >&2
      sleep 5
      url=$(printf '%s' "$payload" | gh api -X POST "repos/${REPO}/issues" --input - --jq '.html_url')
    else
      echo "  failed creating ${title}: ${url}" >&2
      exit 1
    fi
  fi
  ISSUE_NUM_BY_SLOT["$slot"]="created"
  ISSUE_TITLE_BY_SLOT["$slot"]="$title"
  echo "  created: ${url}"
  sleep 0.35
done < <(jq -c '.issues[]' "$SEED_FILE")

echo "Done. All ${LABEL_COUNT} labels, ${MS_COUNT} milestones, and ${ISSUE_COUNT} issues seeded in ${REPO}."
