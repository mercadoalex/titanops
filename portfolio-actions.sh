#!/usr/bin/env bash
#
# portfolio-actions.sh: the three manual follow-ups from the portfolio review, in one run.
#
#   1. Dynatrace token leaked in ebeecontrol history (commit 69c652d, terraform/miplan)
#   2. Create mercadoalex/.github and push the shared workflows
#   3. Generate INTEGRATION_SECRET_ENCRYPTION_KEY for OllinAI and run the secret migration
#
# Run it on YOUR machine (needs gh logged in with repo-create rights, git, python3, node/npx).
# Nothing destructive happens without a typed confirmation. Each step can be run alone:
#
#   ./portfolio-actions.sh            # all steps, asking before each
#   ./portfolio-actions.sh 2          # only step 2
#   ./portfolio-actions.sh 1 3        # steps 1 and 3
#
# Env (all optional):
#   WORKDIR            where repos are cloned          (default: ./portfolio-work)
#   GITHUB_OWNER       GitHub user/org                 (default: mercadoalex)
#   SHARED_GITHUB_DIR  staged .github content          (default: fetched from titanops branch staging/github-shared)
#   OLLINAI_DB_ENV     extra env for the migration script, e.g. AWS_REGION=us-east-1

set -euo pipefail

OWNER="${GITHUB_OWNER:-mercadoalex}"
WORKDIR="${WORKDIR:-$PWD/portfolio-work}"
SHARED_DIR="${SHARED_GITHUB_DIR:-$WORKDIR/github-shared}"
STEPS=("$@"); [ ${#STEPS[@]} -eq 0 ] && STEPS=(1 2 3)

say()  { printf '\n\033[1m== %s\033[0m\n' "$*"; }
note() { printf '   %s\n' "$*"; }
need() { command -v "$1" >/dev/null 2>&1 || { echo "missing required tool: $1" >&2; exit 1; }; }
ask()  { local a; read -r -p "$1 [y/N] " a; [[ "$a" =~ ^[Yy]$ ]]; }
confirm_typed() { local a; read -r -p "$1 Type '$2' to continue: " a; [ "$a" = "$2" ]; }
want() { local s; for s in "${STEPS[@]}"; do [ "$s" = "$1" ] && return 0; done; return 1; }

need git; need gh
mkdir -p "$WORKDIR"

# ---------------------------------------------------------------- step 1
step1() {
  say "Step 1: Dynatrace token in ebeecontrol history"
  note "A. REVOKE FIRST (cannot be automated safely, and must not use the leaked value):"
  note "   Dynatrace > Access tokens > find the token starting 'dt0c01.' > Delete."
  note "   Also review its recent use in Dynatrace audit logs."
  ask "Have you revoked the token in Dynatrace?" || { note "Revoke it, then rerun: $0 1"; return 0; }

  note ""
  note "B. Optional: purge terraform/miplan from history (rewrites history, force-pushes main)."
  note "   Consequences: open PRs break, every clone must be re-cloned, forks keep old commits."
  note "   Merge ebeecontrol PR #1 first. Revoking (A) is what actually removes the risk."
  ask "Rewrite ebeecontrol history now?" || { note "Skipped history rewrite."; return 0; }
  need git-filter-repo 2>/dev/null || need "git filter-repo" || true
  git filter-repo --help >/dev/null 2>&1 || { echo "install git-filter-repo (pip install git-filter-repo)" >&2; return 1; }

  local d="$WORKDIR/ebeecontrol-rewrite"
  rm -rf "$d"
  git clone "https://github.com/$OWNER/ebeecontrol.git" "$d"
  git -C "$d" branch -a > "$WORKDIR/ebeecontrol-branches-before.txt"
  git clone --mirror "https://github.com/$OWNER/ebeecontrol.git" "$WORKDIR/ebeecontrol-backup.git"
  note "Backup mirror: $WORKDIR/ebeecontrol-backup.git"

  git -C "$d" filter-repo --invert-paths --path terraform/miplan --force
  if git -C "$d" log --all --oneline -- terraform/miplan | grep -q .; then
    echo "terraform/miplan still present in history; aborting" >&2; return 1
  fi
  note "Local rewrite done. File no longer appears in any commit."
  confirm_typed "About to FORCE-PUSH all branches of $OWNER/ebeecontrol." "rewrite-ebeecontrol" \
    || { note "Not pushed. Rewritten clone is at $d"; return 0; }
  git -C "$d" remote add origin "https://github.com/$OWNER/ebeecontrol.git" 2>/dev/null || true
  git -C "$d" push --force --all origin
  git -C "$d" push --force --tags origin
  note "Pushed. Ask GitHub Support to purge cached views if the repo had forks or public PR refs."
  note "Reopen/rebase ebeecontrol PR #1 if GitHub closed it."
}

# ---------------------------------------------------------------- step 2
step2() {
  say "Step 2: create $OWNER/.github and push shared workflows"
  if [ ! -d "$SHARED_DIR/.git" ]; then
    note "Fetching staged content from $OWNER/titanops branch staging/github-shared"
    git clone --branch staging/github-shared --single-branch \
      "https://github.com/$OWNER/titanops.git" "$SHARED_DIR"
    git -C "$SHARED_DIR" remote remove origin
    git -C "$SHARED_DIR" branch -m main
  fi
  if gh api "repos/$OWNER/.github" >/dev/null 2>&1; then
    note "Repo already exists."
  else
    ask "Create public repo $OWNER/.github?" || return 0
    gh repo create "$OWNER/.github" --public \
      --description "Shared workflows and community health files"
  fi
  local branch; branch="$(git -C "$SHARED_DIR" branch --show-current)"
  git -C "$SHARED_DIR" remote get-url origin >/dev/null 2>&1 \
    || git -C "$SHARED_DIR" remote add origin "https://github.com/$OWNER/.github.git"
  git -C "$SHARED_DIR" push -u origin "$branch"
  note "Pushed branch '$branch'. Default branch should be main; if not: gh repo edit $OWNER/.github --default-branch $branch"
  note "Next: point each repo's CI at the reusable workflows (see templates/callers)."
}

# ---------------------------------------------------------------- step 3
step3() {
  say "Step 3: OllinAI integration-secret encryption key and migration"
  need python3
  local key
  key="$(python3 -c 'import secrets;print(secrets.token_hex(32))')"
  local keyfile="$WORKDIR/ollinai-integration-key.txt"
  umask 077
  printf '%s\n' "$key" > "$keyfile"
  note "Generated a 64-hex-char key. Saved to: $keyfile (mode 600)."
  note "BACK IT UP somewhere separate from the database (password manager). Losing it makes"
  note "encrypted secrets unreadable."
  note ""
  note "Set it in EVERY environment that runs the API, BEFORE deploying PR #7:"
  if command -v vercel >/dev/null 2>&1 && ask "Set it on Vercel now (production, preview, development)?"; then
    local e
    for e in production preview development; do
      printf '%s' "$key" | vercel env add INTEGRATION_SECRET_ENCRYPTION_KEY "$e" || true
    done
  else
    note "  Vercel dashboard > Project > Settings > Environment Variables"
    note "  Name: INTEGRATION_SECRET_ENCRYPTION_KEY   Value: contents of $keyfile"
  fi

  ask "Run the secret migration now (needs AWS creds for DynamoDB in your shell)?" || {
    note "Later: see OllinAI- docs/DEPLOYMENT.md section 4b."; return 0; }
  need npx
  local d="$WORKDIR/OllinAI-"
  [ -d "$d/.git" ] || git clone "https://github.com/$OWNER/OllinAI-.git" "$d"
  git -C "$d" fetch origin fix/security-critical
  note "Using the migration script from branch fix/security-critical (PR #7)."
  git -C "$d" checkout fix/security-critical
  (cd "$d" && npm ci)
  note "Backing up first:"
  (cd "$d" && scripts/dynamodb-backup.sh)
  note "Dry run:"
  (cd "$d" && env ${OLLINAI_DB_ENV:-} INTEGRATION_SECRET_ENCRYPTION_KEY="$key" \
      npx tsx scripts/migrate-integration-secrets.ts)
  ask "Dry run looks right. Apply?" || { note "Not applied."; return 0; }
  (cd "$d" && env ${OLLINAI_DB_ENV:-} INTEGRATION_SECRET_ENCRYPTION_KEY="$key" \
      npx tsx scripts/migrate-integration-secrets.ts --apply)
  note "Done. Old backups still hold plaintext secrets: rotate integrations if backups were exposed."
  note "Now merge and deploy OllinAI PR #7."
}

want 1 && step1
want 2 && step2
want 3 && step3
say "Finished. Tell Kiro which steps completed and we continue with the next item."
