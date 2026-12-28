#!/bin/bash

# Colors for output
GREEN='\033[0;32m'
BLUE='\033[0;34m'
RED='\033[0;31m'
YELLOW='\033[0;33m'
NC='\033[0m' # No Color

if [ $# -eq 0 ]; then
    echo -e "${RED}Error: Spec name required${NC}" >&2
    echo "Usage: $0 <spec-name>" >&2
    echo "Example: $0 add-auth-flow" >&2
    exit 1
fi

SPEC_NAME=$1
WORKTREES_DIR="${KAIRON_WORKTREES_DIR:-.worktrees}"
WORKTREES_DIR="${WORKTREES_DIR%/}"
WORKTREE_PATH="${WORKTREES_DIR}/${SPEC_NAME}"
BRANCH_NAME="spec/${SPEC_NAME}"
MERGE_SHA="${KAIRON_MERGE_SHA:-}"

case "$WORKTREE_PATH" in
    /*|[A-Za-z]:/*|[A-Za-z]:\\*)
        FULL_WORKTREE_PATH="$WORKTREE_PATH"
        ;;
    *)
        FULL_WORKTREE_PATH="$(pwd)/${WORKTREE_PATH}"
        ;;
esac

echo -e "${BLUE}Merging worktree for spec ${SPEC_NAME}...${NC}"

if [ -n "$MERGE_SHA" ]; then
    if ! git rev-parse --verify --quiet "${MERGE_SHA}^{commit}" >/dev/null; then
        echo -e "${RED}Error: Merge commit ${MERGE_SHA} does not exist.${NC}" >&2
        exit 1
    fi
    MERGE_TARGET="$MERGE_SHA"
    MERGE_MSG="Merge ${BRANCH_NAME} (${MERGE_SHA})"
else
    # Idempotency: if worktree/branch doesn't exist, warn and exit 0
    if ! git rev-parse --verify --quiet "refs/heads/${BRANCH_NAME}^{commit}" >/dev/null; then
        echo -e "${YELLOW}Warning: Branch ${BRANCH_NAME} does not exist. Nothing to merge.${NC}"
        exit 0
    fi
    MERGE_TARGET="$BRANCH_NAME"
    MERGE_MSG="Merge ${BRANCH_NAME}"
fi

# Attempt merge
if git merge "$MERGE_TARGET" --no-ff -m "$MERGE_MSG"; then
    echo -e "${GREEN}✓ Merge successful${NC}"

    EXPECTED_SHA="$MERGE_SHA"
    if [ -z "$EXPECTED_SHA" ]; then
        EXPECTED_SHA=$(git rev-parse --verify --quiet "HEAD^2^{commit}" 2>/dev/null || true)
    fi
    CURRENT_BRANCH_SHA=$(git rev-parse --verify --quiet "refs/heads/${BRANCH_NAME}^{commit}" 2>/dev/null || true)
    if [ -n "$EXPECTED_SHA" ] && [ -n "$CURRENT_BRANCH_SHA" ] && [ "$CURRENT_BRANCH_SHA" != "$EXPECTED_SHA" ]; then
        echo -e "${YELLOW}Warning: Branch ${BRANCH_NAME} moved to ${CURRENT_BRANCH_SHA} (merged ${EXPECTED_SHA}); preserving worktree and branch.${NC}"
    else
        # Parse NUL-delimited porcelain output so custom paths and paths
        # containing newlines/spaces are matched reliably by branch or path.
        HAS_WORKTREE=0
        MATCHED_WORKTREE_PATH=""
        MATCHED_WORKTREE_LOCKED=0
        MATCHED_WORKTREE_COUNT=0
        NORM_EXPECTED_WT="${FULL_WORKTREE_PATH%/}"
        CAN_CLEANUP=1

        if ! git worktree list --porcelain -z >/dev/null 2>&1; then
            CAN_CLEANUP=0
            echo -e "${YELLOW}Warning: Could not inspect registered worktrees; preserving worktree and branch.${NC}"
        else
            WT_CUR_PATH=""
            WT_CUR_BRANCH=""
            WT_CUR_LOCKED=0

            check_wt_record() {
                if [ -z "$WT_CUR_PATH" ]; then
                    return
                fi
                local norm_cur="${WT_CUR_PATH%/}"
                if [ "$WT_CUR_BRANCH" = "refs/heads/${BRANCH_NAME}" ] || [ "$norm_cur" = "$NORM_EXPECTED_WT" ]; then
                    HAS_WORKTREE=1
                    MATCHED_WORKTREE_COUNT=$((MATCHED_WORKTREE_COUNT + 1))
                    if [ "$MATCHED_WORKTREE_COUNT" -eq 1 ]; then
                        MATCHED_WORKTREE_PATH="$WT_CUR_PATH"
                    fi
                    if [ "$WT_CUR_LOCKED" -eq 1 ]; then
                        MATCHED_WORKTREE_LOCKED=1
                    fi
                fi
            }

            while IFS= read -r -d '' entry; do
                if [ -z "$entry" ]; then
                    check_wt_record
                    WT_CUR_PATH=""
                    WT_CUR_BRANCH=""
                    WT_CUR_LOCKED=0
                    continue
                fi
                case "$entry" in
                    worktree\ *)
                        WT_CUR_PATH="${entry#worktree }"
                        ;;
                    branch\ *)
                        WT_CUR_BRANCH="${entry#branch }"
                        ;;
                    locked|locked\ *)
                        WT_CUR_LOCKED=1
                        ;;
                esac
            done < <(git worktree list --porcelain -z 2>/dev/null)
            check_wt_record
        fi

        if [ "$CAN_CLEANUP" -eq 1 ] && [ "$HAS_WORKTREE" -eq 1 ]; then
            if [ "$MATCHED_WORKTREE_COUNT" -gt 1 ]; then
                CAN_CLEANUP=0
                echo -e "${YELLOW}Warning: Multiple worktrees match ${BRANCH_NAME}; preserving worktrees and branch.${NC}"
            elif [ "$MATCHED_WORKTREE_LOCKED" -eq 1 ]; then
                CAN_CLEANUP=0
                echo -e "${YELLOW}Warning: Worktree ${MATCHED_WORKTREE_PATH} is locked; preserving worktree and branch.${NC}"
            elif [ ! -d "$MATCHED_WORKTREE_PATH" ]; then
                CAN_CLEANUP=0
                echo -e "${YELLOW}Warning: Worktree ${MATCHED_WORKTREE_PATH} directory missing; preserving branch until pruned.${NC}"
            else
                WT_REF=$(git -C "$MATCHED_WORKTREE_PATH" symbolic-ref --quiet HEAD 2>/dev/null || true)
                if [ "$WT_REF" != "refs/heads/${BRANCH_NAME}" ]; then
                    CAN_CLEANUP=0
                    echo -e "${YELLOW}Warning: Worktree ${MATCHED_WORKTREE_PATH} is on ${WT_REF:-detached HEAD} (expected refs/heads/${BRANCH_NAME}); preserving worktree and branch.${NC}"
                elif [ -n "$(git -C "$MATCHED_WORKTREE_PATH" status --porcelain 2>/dev/null)" ]; then
                    CAN_CLEANUP=0
                    echo -e "${YELLOW}Warning: Worktree ${MATCHED_WORKTREE_PATH} has uncommitted changes; preserving worktree and branch.${NC}"
                elif [ -n "$EXPECTED_SHA" ]; then
                    WT_HEAD=$(git -C "$MATCHED_WORKTREE_PATH" rev-parse --verify --quiet "HEAD^{commit}" 2>/dev/null || true)
                    if [ "$WT_HEAD" != "$EXPECTED_SHA" ]; then
                        CAN_CLEANUP=0
                        echo -e "${YELLOW}Warning: Worktree ${MATCHED_WORKTREE_PATH} HEAD moved to ${WT_HEAD} (merged ${EXPECTED_SHA}); preserving worktree and branch.${NC}"
                    fi
                fi
            fi
        fi

        if [ "$CAN_CLEANUP" -eq 1 ]; then
            DELETE_OLD_SHA="${EXPECTED_SHA:-$CURRENT_BRANCH_SHA}"
            if [ "$HAS_WORKTREE" -eq 1 ]; then
                # Remove the clean, unlocked builder worktree FIRST while
                # refs/heads/<branch> remains attached. If a concurrent builder
                # commit lands before removal, HEAD is still attached so the
                # commit advances refs/heads/<branch>; the subsequent atomic
                # compare-and-delete then refuses to delete the branch and the
                # commit stays reachable on refs/heads/<branch>.
                if git worktree remove "$MATCHED_WORKTREE_PATH" 2>/dev/null; then
                    echo -e "${GREEN}✓ Worktree removed${NC}"
                else
                    CAN_CLEANUP=0
                    echo -e "${YELLOW}Warning: Worktree ${MATCHED_WORKTREE_PATH} could not be cleanly removed (dirty or locked); preserving worktree and branch.${NC}"
                fi
            fi

            if [ "$CAN_CLEANUP" -eq 1 ] && [ -n "$CURRENT_BRANCH_SHA" ]; then
                # Atomic compare-and-delete: fails immediately if a concurrent
                # commit advanced refs/heads/<branch> past DELETE_OLD_SHA.
                if git update-ref -d "refs/heads/${BRANCH_NAME}" "$DELETE_OLD_SHA" 2>/dev/null; then
                    echo -e "${GREEN}✓ Branch ${BRANCH_NAME} deleted${NC}"
                else
                    echo -e "${YELLOW}Warning: Branch ${BRANCH_NAME} advanced concurrently (expected ${DELETE_OLD_SHA}); preserving branch.${NC}"
                fi
            fi
        fi
    fi

    # Prune stale worktree entries
    git worktree prune
    echo -e "${GREEN}✓ Worktree entries pruned${NC}"
else
    # Merge failed — check for conflicts
    CONFLICTING_FILES=$(git diff --name-only --diff-filter=U 2>/dev/null)

    echo -e "${RED}✗ Merge conflict detected for spec ${SPEC_NAME}${NC}" >&2
    if [ -n "$CONFLICTING_FILES" ]; then
        echo -e "${RED}Conflicting files:${NC}" >&2
        echo "$CONFLICTING_FILES" | while read -r f; do
            echo -e "${RED}  - ${f}${NC}" >&2
        done
    fi

    # Abort the merge to restore clean state
    git merge --abort
    echo -e "${YELLOW}Merge aborted. Worktree preserved at ${WORKTREE_PATH} for manual resolution.${NC}" >&2
    exit 1
fi
