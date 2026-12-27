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
        HAS_WORKTREE=0
        if [ -d "$WORKTREE_PATH" ] && git worktree list --porcelain | grep -qxF "worktree ${FULL_WORKTREE_PATH}"; then
            HAS_WORKTREE=1
        fi

        CAN_CLEANUP=1
        if [ "$HAS_WORKTREE" -eq 1 ]; then
            if [ -n "$(git -C "$WORKTREE_PATH" status --porcelain 2>/dev/null)" ]; then
                CAN_CLEANUP=0
                echo -e "${YELLOW}Warning: Worktree ${WORKTREE_PATH} has uncommitted changes; preserving worktree and branch.${NC}"
            elif [ -n "$EXPECTED_SHA" ]; then
                WT_HEAD=$(git -C "$WORKTREE_PATH" rev-parse --verify --quiet "HEAD^{commit}" 2>/dev/null || true)
                if [ "$WT_HEAD" != "$EXPECTED_SHA" ]; then
                    CAN_CLEANUP=0
                    echo -e "${YELLOW}Warning: Worktree ${WORKTREE_PATH} HEAD moved to ${WT_HEAD} (merged ${EXPECTED_SHA}); preserving worktree and branch.${NC}"
                fi
            fi
        fi

        if [ "$CAN_CLEANUP" -eq 1 ]; then
            BRANCH_DELETED=0
            if [ -n "$CURRENT_BRANCH_SHA" ]; then
                DELETE_OLD_SHA="${EXPECTED_SHA:-$CURRENT_BRANCH_SHA}"
                # Atomic compare-and-delete: fails immediately if a concurrent
                # builder commit advanced refs/heads/<branch> past DELETE_OLD_SHA.
                if git update-ref -d "refs/heads/${BRANCH_NAME}" "$DELETE_OLD_SHA" 2>/dev/null; then
                    BRANCH_DELETED=1
                else
                    CAN_CLEANUP=0
                    echo -e "${YELLOW}Warning: Branch ${BRANCH_NAME} advanced concurrently (expected ${DELETE_OLD_SHA}); preserving worktree and branch.${NC}"
                fi
            fi

            if [ "$CAN_CLEANUP" -eq 1 ]; then
                if [ "$HAS_WORKTREE" -eq 1 ]; then
                    # Detach the worktree HEAD to the exact merged SHA after the
                    # atomic branch delete so git worktree remove (without --force)
                    # evaluates cleanliness against the merged tree rather than an
                    # unborn ref, while still protecting locked or dirty checkouts.
                    if [ "$BRANCH_DELETED" -eq 1 ]; then
                        git -C "$WORKTREE_PATH" update-ref --no-deref HEAD "$DELETE_OLD_SHA" 2>/dev/null || true
                    fi
                    if git worktree remove "$WORKTREE_PATH" 2>/dev/null; then
                        echo -e "${GREEN}✓ Worktree removed${NC}"
                        if [ "$BRANCH_DELETED" -eq 1 ]; then
                            echo -e "${GREEN}✓ Branch ${BRANCH_NAME} deleted${NC}"
                        fi
                    else
                        if [ "$BRANCH_DELETED" -eq 1 ]; then
                            # Restore branch atomically only if still absent and re-attach HEAD.
                            git update-ref "refs/heads/${BRANCH_NAME}" "$DELETE_OLD_SHA" "" 2>/dev/null || true
                            git -C "$WORKTREE_PATH" symbolic-ref HEAD "refs/heads/${BRANCH_NAME}" 2>/dev/null || true
                        fi
                        echo -e "${YELLOW}Warning: Worktree ${WORKTREE_PATH} could not be cleanly removed (dirty or locked); preserving worktree and branch.${NC}"
                    fi
                elif [ "$BRANCH_DELETED" -eq 1 ]; then
                    echo -e "${GREEN}✓ Branch ${BRANCH_NAME} deleted${NC}"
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
