# shellcheck shell=bash
# Sourced by the mutation-gate selftests. A git hook exports GIT_DIR, with which
# every git command in a scratch directory works on the repository being pushed
# instead; the decoy stands for that repository.

# decoy_repo <dir>: make the decoy in <dir> and remember its state.
decoy_repo() {
  decoy="$1"
  git init -q "$decoy"
  mkdir "$decoy/ui"
  echo '{}' > "$decoy/ui/package.json"
  git -C "$decoy" add -A
  git -C "$decoy" -c user.name=t -c user.email=t@invalid commit -qm decoy
  decoy_before="$(decoy_state)"
}

decoy_state() { git -C "$decoy" rev-parse HEAD; git -C "$decoy" status --porcelain; }

# unchanged_ <name>: the decoy is as it was made. Counts a failure in $failed.
unchanged_() {
  if [[ "$(decoy_state)" == "$decoy_before" ]]; then
    printf 'ok    %s\n' "$1"
  else
    printf 'FAIL  %s: the other repository changed\n' "$1"
    failed=$((failed + 1))
  fi
}
