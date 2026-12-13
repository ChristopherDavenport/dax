# The uv fragment: uv and uvx at /usr/local/bin, and the Python versions
# UV_PYTHONS names, installed under /usr/local/uv/python, on the base or on
# the image before it. For a box whose work runs Python.
#
# UV_VERSION picks the uv release and has no default; the Makefile takes it
# from the host (`uv --version`), and the build fails when it is empty.
# UV_PYTHONS is a space-separated list such as "3.13.14 3.14.7", taken from
# the host's `uv python list --only-installed`; empty installs no Python.
# A version this uv has no download for (the host's may have come from
# another uv release) is a warning, not a failure: a box running uv uses
# the host's Pythons, at their own paths, and these are its fallback.
# The archive is checked against the .sha256 published beside it at build
# time, so no sum is written here.
ARG BASE=dax-workspace-base:latest
FROM ${BASE}

ARG UV_VERSION
ARG UV_PYTHONS
ARG TARGETARCH

RUN set -eux; \
    [ -n "${UV_VERSION}" ] || { echo "UV_VERSION is empty: pass --build-arg UV_VERSION=..." >&2; exit 1; }; \
    case "${TARGETARCH}" in \
      amd64) triple=x86_64-unknown-linux-gnu ;; \
      arm64) triple=aarch64-unknown-linux-gnu ;; \
      *) echo "no uv archive for '${TARGETARCH}'" >&2; exit 1 ;; \
    esac; \
    cd /tmp; \
    file="uv-${triple}.tar.gz"; \
    base="https://github.com/astral-sh/uv/releases/download/${UV_VERSION}"; \
    curl -fsSL -o "${file}" "${base}/${file}"; \
    curl -fsSL -o "${file}.sha256" "${base}/${file}.sha256"; \
    sum=$(awk '{ print $1 }' "${file}.sha256"); \
    echo "${sum}  ${file}" | sha256sum -c -; \
    tar -C /usr/local/bin --strip-components=1 -xzf "${file}" "uv-${triple}/uv" "uv-${triple}/uvx"; \
    rm "${file}" "${file}.sha256"; \
    if [ -n "${UV_PYTHONS}" ]; then \
      for v in ${UV_PYTHONS}; do \
        UV_NO_CACHE=1 UV_PYTHON_INSTALL_DIR=/usr/local/uv/python uv python install --no-bin "${v}" \
          || echo "warning: uv ${UV_VERSION} has no download for Python ${v}; the image goes without it" >&2; \
      done; \
      mkdir -p /usr/local/uv/python; \
      chmod -R a+rX /usr/local/uv; \
    fi

# The box replaces this with its host's `uv python dir` when the uv
# ecosystem applies, so an existing .venv finds the interpreter it was made
# with. The Pythons above serve a box with no host Pythons.
ENV UV_PYTHON_INSTALL_DIR=/usr/local/uv/python
