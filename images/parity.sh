#!/usr/bin/env bash
# parity.sh IMAGE RUNTIME...
#
# Runs one probe on this machine and in IMAGE under each RUNTIME, with the
# box's docker flags, and prints the results side by side. A row whose
# key is listed in expected_keys may differ by design (see README.md);
# any other difference is a failure.
#
# Exits 0 when every other key matches the host under every runtime that
# ran, 1 otherwise. A runtime docker does not have is skipped, and said so.
set -euo pipefail

# Keys that differ by design: the box's home is a tmpfs at /home/dax, the
# module cache lives there, and a sandbox has its own kernel.
expected_keys=" kernel home gomodcache "

if [ $# -lt 2 ]; then
  echo "usage: parity.sh IMAGE RUNTIME..." >&2
  exit 2
fi
image=$1
shift

probe_dir=$(mktemp -d)
project_dir=$(mktemp -d)
trap 'rm -rf "$probe_dir" "$project_dir"' EXIT

# The probe prints key=value lines. It runs on the host and in the image,
# from the project directory.
cat > "$probe_dir/probe.sh" <<'PROBE'
#!/usr/bin/env bash
p() { printf '%s=%s\n' "$1" "$2"; }
f="$PWD/.parity-write-$$"
p bash "$(bash --version | head -1)"
p git "$(git --version 2>&1 || echo none)"
p go "$(go version 2>/dev/null || echo none)"
p glibc "$(ldd --version | head -1 | awk '{print $NF}')"
p lang "$LANG"
p umask "$(umask)"
p uid "$(id -u)"
p gid "$(id -g)"
p user "$(id -un 2>&1 || true)"
p pwd "$PWD"
if owner=$({ : > "$f" && stat -c %u:%g "$f"; } 2>/dev/null); then
  p write_owner "$owner"
else
  p write_owner fail
fi
rm -f "$f"
if err=$(git -C "$PWD" status --porcelain 2>&1 >/dev/null); then
  p git_status ok
else
  p git_status "fail: $(printf '%s\n' "$err" | head -1)"
fi
p git_identity "$(git config user.email || echo unset)"
p home "$HOME"
p gomodcache "$(go env GOMODCACHE 2>/dev/null || echo none)"
p kernel "$(uname -r)"
p nproc "$(nproc)"
PROBE
chmod 0755 "$probe_dir/probe.sh"

# The project: a fresh git repository with one commit.
git init -q "$project_dir"
echo parity > "$project_dir/README"
git -C "$project_dir" add README
git -C "$project_dir" -c user.name=x -c user.email=x@x commit -q -m parity

results="$probe_dir/results"
mkdir "$results"

host_uid=$(id -u)
host_gid=$(id -g)

# dax's own binary, mounted in the box as /usr/local/bin/dax, when there is one.
dax_bin=$(command -v dax || true)
dax_mount=()
if [ -n "$dax_bin" ]; then
  dax_mount=(-v "$dax_bin:/usr/local/bin/dax:ro")
fi

(cd "$project_dir" && bash "$probe_dir/probe.sh") > "$results/host" 2> "$results/host.err" || {
  echo "the probe failed on the host:" >&2
  cat "$results/host.err" >&2
  exit 1
}

registered=$(docker info --format '{{range $k, $v := .Runtimes}}{{$k}} {{end}}')

cols=()
failed=0
for rt in "$@"; do
  case " $registered " in
    *" $rt "*) ;;
    *)
      echo "runtime $rt is not registered with docker; skipped" >&2
      continue
      ;;
  esac
  cols+=("$rt")
  # Same flags as internal/box's RunArgs, with the probe in place of sleep.
  if ! docker run --rm \
      --runtime "$rt" \
      --user "$host_uid:$host_gid" \
      --cap-drop ALL \
      --security-opt no-new-privileges \
      --read-only \
      --tmpfs /tmp:exec \
      --tmpfs /home/dax:exec,mode=1777 \
      -e HOME=/home/dax \
      -e GOPATH=/home/dax/go \
      --network none \
      -v "$probe_dir:$probe_dir:ro" \
      -v "$project_dir:$project_dir" \
      -w "$project_dir" \
      ${dax_mount[@]+"${dax_mount[@]}"} \
      "$image" bash "$probe_dir/probe.sh" \
      > "$results/$rt" 2> "$results/$rt.err"; then
    echo "runtime $rt: the container failed: $(head -1 "$results/$rt.err")" >&2
    failed=1
  fi
done

if [ ${#cols[@]} -eq 0 ]; then
  echo "no registered runtime to check" >&2
  exit 1
fi

# lookup FILE KEY prints the value of KEY in FILE, or (missing).
lookup() {
  local line
  while IFS= read -r line; do
    if [ "${line%%=*}" = "$2" ]; then
      printf '%s' "${line#*=}"
      return 0
    fi
  done < "$1"
  printf '(missing)'
}

keys=()
while IFS= read -r line; do
  keys+=("${line%%=*}")
done < "$results/host"

printf '%-10s %-32s' key host
for rt in "${cols[@]}"; do
  printf ' %-32s' "$rt"
done
printf ' result\n'

for k in "${keys[@]}"; do
  h=$(lookup "$results/host" "$k")
  same=1
  line=$(printf '%-10s %-32s' "$k" "$h")
  for rt in "${cols[@]}"; do
    v=$(lookup "$results/$rt" "$k")
    if [ "$v" != "$h" ]; then
      same=0
    fi
    line+=$(printf ' %-32s' "$v")
  done
  if [ "$same" = 1 ]; then
    mark=same
  elif [[ $expected_keys == *" $k "* ]]; then
    mark=expected
  else
    mark=DIFFERS
    failed=1
  fi
  printf '%s %s\n' "$line" "$mark"
done

if [ "$failed" = 0 ]; then
  echo "parity: every key that is not expected matches the host under every runtime"
else
  echo "parity: some keys differ from the host"
fi
exit "$failed"
