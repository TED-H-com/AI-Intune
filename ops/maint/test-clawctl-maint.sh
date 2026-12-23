#!/bin/bash
set -euo pipefail
if (( EUID == 0 )); then
    printf 'Run this test suite as a non-root user.\n' >&2
    exit 2
fi
root=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
wrapper=$root/clawctl-maint
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export CLAWCTL_MAINT_TEST=1 CLAWCTL_MAINT_DRYEXEC=1
export CLAWCTL_MAINT_LOG=$tmp/log
export CLAWCTL_MAINT_CONF=${1:-$tmp/conf}
export SUDO_USER='test user'
printf 'NPM_BIN=/usr/bin/true\n' > "$tmp/conf"
count=0
check() {
    local expected=$1 needle=$2 output rc=0 before after
    shift 2
    before=$(wc -l < "$CLAWCTL_MAINT_LOG")
    output=$("$wrapper" "$@" 2>&1) || rc=$?
    after=$(wc -l < "$CLAWCTL_MAINT_LOG")
    if [[ $rc != "$expected" || $output != *"$needle"* || $after -ne $((before + 1)) ]]; then
        printf 'FAIL (%s): %s\n%s\n' "$rc" "$*" "$output" >&2
        exit 1
    fi
    if [[ $expected != 0 ]]; then
        [[ $output != *' rebuild -g '* ]] || exit 1
    elif [[ $1 == npm ]]; then
        [[ $output == "$needle " ]] || { printf 'Expected: %s\nActual: %s\n' "$needle" "$output" >&2; exit 1; }
    fi
    [[ $(tail -n 1 "$CLAWCTL_MAINT_LOG") == *" exit=$rc" ]] || exit 1
    count=$((count + 1))
}
: > "$CLAWCTL_MAINT_LOG"
base='env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin HOME=/root LANG=C.UTF-8'
for sub in update upgrade dist-upgrade autoremove; do
    check 0 "$base DEBIAN_FRONTEND=noninteractive /usr/bin/apt-get -y $sub" apt "$sub"
done
check 0 'install -- curl libfoo:amd64=1.2~rc1 foo+bar' apt install curl libfoo:amd64=1.2~rc1 foo+bar
check 0 "$base /usr/sbin/reboot" reboot
for verb in restart start stop; do
    check 0 "/usr/bin/systemctl $verb foo@bar.service" svc "$verb" foo@bar
    check 0 "/usr/bin/systemctl $verb foo.service" svc "$verb" foo.service
done
check 0 '/usr/bin/systemctl --no-pager status foo.service' svc status foo
for pkg in ./x.deb x.deb '-o' foo/bar '--help' ''; do check 2 Usage: apt install "$pkg"; done
check 2 Usage: apt install -o foo
check 2 Usage: apt install
check 2 Usage: apt update extra
check 2 Usage: apt remove x
check 2 Usage: reboot extra
check 2 Usage: svc edit x
check 2 Usage: svc daemon-reload
check 2 Usage: svc restart 'a b'
check 2 Usage: svc restart --help
check 2 Usage: svc restart x y
for pkg in https://x git+https://x ../x file:x /x .x '-x' '@scope/.x:1'; do
    check 2 Usage: npm install -g --ignore-scripts "$pkg"
done
check 2 Usage: npm install -g x
check 2 Usage: npm install --ignore-scripts -g x
check 2 Usage: npm install -g --ignore-scripts
check 2 Usage: npm install -g --ignore-scripts --dry-run
for verb in install update; do
    for pkg in -- -x --ignore-scripts=false --dry-run=false --allow-scripts=x; do
        check 2 Usage: npm "$verb" -g --ignore-scripts "$pkg"
        check 2 Usage: npm "$verb" -g --ignore-scripts --dry-run "$pkg"
    done
done
check 2 Usage: npm update -g --ignore-scripts x --dry-run
check 2 Usage: npm install -g --ignore-scripts --allow-scripts=foo foo
check 2 Usage: npm rebuild -g foo
check 2 Usage: unknown
check 2 Usage:
# Non-root-owned config must be rejected even in test mode.
saved_conf=$CLAWCTL_MAINT_CONF
export CLAWCTL_MAINT_CONF=$tmp/conf
check 2 Usage: npm install -g --ignore-scripts x
# shellcheck disable=SC2016 # literal $(...) is the point: it must not run
printf 'NPM_BIN=$(touch %s/pwned)\n' "$tmp" > "$tmp/conf"
check 2 Usage: npm update -g --ignore-scripts
[[ ! -e $tmp/pwned ]]
export CLAWCTL_MAINT_CONF=$saved_conf
if [[ $# -ge 1 ]]; then
    npm_env='/usr/bin/env -i PATH=/usr/bin:/usr/sbin:/usr/bin:/sbin:/bin HOME=/root LANG=C.UTF-8'
    npm_base="$npm_env npm_config_ignore_scripts=true /usr/bin/true"
    rebuild=$' \n'"$npm_env /usr/bin/true rebuild -g --ignore-scripts=false --allow-scripts=@anthropic-ai/claude-code <npm root -g>/@anthropic-ai/claude-code"
    export rebuild_packages=foo CLAWCTL_MAINT_REBUILD=foo npm_config_allow_scripts=foo npm_config_ignore_scripts=true
    for verb in install update; do
        check 0 "$npm_base $verb -g --ignore-scripts=true --dry-run=false -- false true$rebuild" npm "$verb" -g --ignore-scripts false true
        check 0 "$npm_base $verb -g --ignore-scripts=true --dry-run=true -- true false" npm "$verb" -g --ignore-scripts --dry-run true false
        check 0 "$npm_base $verb -g --ignore-scripts=true --dry-run=false -- foo @scope/pkg@\^1.2 foo@~2$rebuild" npm "$verb" -g --ignore-scripts foo '@scope/pkg@^1.2' foo@~2
        check 0 "$npm_base $verb -g --ignore-scripts=true --dry-run=true -- foo" npm "$verb" -g --ignore-scripts --dry-run foo
    done
    check 0 "$npm_base update -g --ignore-scripts=true --dry-run=false$rebuild" npm update -g --ignore-scripts
    check 0 "$npm_base update -g --ignore-scripts=true --dry-run=true" npm update -g --ignore-scripts --dry-run
else
    printf 'Npm execution checks require a root-owned config argument (CI supplies it).\n'
fi
# A second root-owned config names an npm this suite may write. The wrapper then
# runs for real against a stand-in that records each call and fails on request.
if [[ $# == 2 ]]; then
    # Only the link goes in the configured directory. All data stays in $tmp.
    setup_stand_in() (
        local stand_in=$1 npm_dir=${1%/*}
        [[ $stand_in == /* && -d $npm_dir && -r $npm_dir ]] || exit 1
        shopt -s dotglob nullglob
        for _ in "$npm_dir"/*; do
            printf '%s is not empty; the stand-in checks were not run\n' "$npm_dir" >&2
            exit 1
        done
        [[ -w $npm_dir && ! -d $stand_in ]] || exit 1
        ln -s "$tmp/npm" "$stand_in"
    )
    mkdir "$tmp/occupied"
    : > "$tmp/occupied/.keep"
    printf 'keep\n' > "$tmp/occupied/calls"
    rc=0
    output=$(setup_stand_in "$tmp/occupied/npm" 2>&1) || rc=$?
    if [[ $rc != 1 || $output != "$tmp/occupied is not empty; the stand-in checks were not run" ||
          ! -f $tmp/occupied/calls || $(< "$tmp/occupied/calls") != keep ]]; then
        printf 'FAIL: stand-in setup must refuse a nonempty directory and preserve its files.\n' >&2
        exit 1
    fi
    count=$((count + 1))
    cat > "$tmp/npm" <<'STUB'
#!/bin/bash
set -eu
target=$(readlink "${BASH_SOURCE[0]}")
dir=${target%/*}
printf '%s ignore_scripts=%s HOME=%s\n' "$*" "${npm_config_ignore_scripts-unset}" "$HOME" >> "$dir/calls"
if [[ -e $dir/fail-$1 ]]; then exit "$(< "$dir/fail-$1")"; fi
if [[ $1 == root ]]; then cat "$dir/root-output"; fi
if [[ $1 == rebuild ]]; then [[ $# == 5 ]]; fi
STUB
    chmod 0755 "$tmp/npm"
    stand_in_conf=$2
    stand_in=$(sed -n 's/^NPM_BIN=//p' "$stand_in_conf")
    setup_stand_in "$stand_in"
    cleanup_stand_in() {
        if [[ $(readlink "$stand_in") == "$tmp/npm" ]]; then
            rm "$stand_in"
        fi
    }
    trap 'cleanup_stand_in; rm -rf "$tmp"' EXIT
    real() {
        local expected=$1 want=$2 rc=0 before after got
        shift 2
        : > "$tmp/calls"
        before=$(wc -l < "$CLAWCTL_MAINT_LOG")
        CLAWCTL_MAINT_DRYEXEC=0 CLAWCTL_MAINT_CONF=$stand_in_conf "$wrapper" "$@" >/dev/null 2>"$tmp/stderr" || rc=$?
        after=$(wc -l < "$CLAWCTL_MAINT_LOG")
        got=$(< "$tmp/calls")
        if [[ $rc != "$expected" || $got != "$want" || $after -ne $((before + 1)) ]]; then
            printf 'FAIL (%s): %s\nExpected calls:\n%s\nActual calls:\n%s\n' "$rc" "$*" "$want" "$got" >&2
            exit 1
        fi
        [[ $(tail -n 1 "$CLAWCTL_MAINT_LOG") == *" exit=$rc" ]] || exit 1
        count=$((count + 1))
    }
    off=' ignore_scripts=true HOME=/root'
    root_call="root -g$off"
    claude_dir="$tmp/npm root/@anthropic-ai/claude-code"
    rebuild_call="rebuild -g --ignore-scripts=false --allow-scripts=@anthropic-ai/claude-code $claude_dir ignore_scripts=unset HOME=/root"
    mkdir -p "$claude_dir"
    : > "$claude_dir/package.json"
    printf '%s\n' "$tmp/npm root" > "$tmp/root-output"
    real 2 '' npm install -g --ignore-scripts
    real 2 '' npm install -g --ignore-scripts --dry-run
    for verb in install update; do
        real 0 "$verb -g --ignore-scripts=true --dry-run=false -- foo$off"$'\n'"$root_call"$'\n'"$rebuild_call" npm "$verb" -g --ignore-scripts foo
        real 0 "$verb -g --ignore-scripts=true --dry-run=true -- foo$off" npm "$verb" -g --ignore-scripts --dry-run foo
        real 0 "$verb -g --ignore-scripts=true --dry-run=false -- true false$off"$'\n'"$root_call"$'\n'"$rebuild_call" npm "$verb" -g --ignore-scripts true false
        real 0 "$verb -g --ignore-scripts=true --dry-run=true -- false true$off" npm "$verb" -g --ignore-scripts --dry-run false true
    done
    update_call="update -g --ignore-scripts=true --dry-run=false$off"
    real 0 "$update_call"$'\n'"$root_call"$'\n'"$rebuild_call" npm update -g --ignore-scripts
    real 0 "update -g --ignore-scripts=true --dry-run=true$off" npm update -g --ignore-scripts --dry-run
    # The first failing npm command is the exit status, and nothing runs after it.
    install_call="install -g --ignore-scripts=true --dry-run=false -- foo$off"
    printf '37\n' > "$tmp/fail-install"
    real 37 "$install_call" npm install -g --ignore-scripts foo
    rm "$tmp/fail-install"
    printf '38\n' > "$tmp/fail-root"
    real 38 "$install_call"$'\n'"$root_call" npm install -g --ignore-scripts foo
    rm "$tmp/fail-root"
    printf '39\n' > "$tmp/fail-rebuild"
    real 39 "$install_call"$'\n'"$root_call"$'\n'"$rebuild_call" npm install -g --ignore-scripts foo
    rm "$tmp/fail-rebuild"
    # Without Claude Code in the global root there is nothing to rebuild.
    rm "$claude_dir/package.json"
    real 0 "$update_call"$'\n'"$root_call" npm update -g --ignore-scripts
    mkdir "$claude_dir/package.json"
    real 0 "$update_call"$'\n'"$root_call" npm update -g --ignore-scripts
    printf '%s\n' 'clawctl-maint: npm root -g did not print an absolute path; Claude Code was not rebuilt. Run it again after fixing the npm configuration.' > "$tmp/root-error"
    for invalid in relative '' '/one\n/two' '/one\n' '/a\tb' '/a\000b'; do
        printf '%b\n' "$invalid" > "$tmp/root-output"
        real 1 "$update_call"$'\n'"$root_call" npm update -g --ignore-scripts
        cmp "$tmp/root-error" "$tmp/stderr"
    done
fi
# Without test mode, an unprivileged invocation must fail before dispatch.
export CLAWCTL_MAINT_TEST=0
# Its production log is intentionally inaccessible; still require rejection.
rc=0
"$wrapper" reboot >/dev/null 2>&1 || rc=$?
[[ $rc == 2 ]]
printf 'Passed %s maintenance checks.\n' "$count"
