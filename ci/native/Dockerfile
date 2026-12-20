# The toolchain native client mods are built with. Both the base image and the
# date of the package archive are pinned, so every build gets the same compiler;
# raise the two together, and rebuild a known release to see what changes.
FROM debian:trixie-slim@sha256:353279db7fe205451ab3aaf24621c31ce51c344b72fc8a1e9e8003dc03833747
RUN rm -f /etc/apt/sources.list.d/* \
 && echo 'deb [check-valid-until=no signed-by=/usr/share/keyrings/debian-archive-keyring.gpg] http://snapshot.debian.org/archive/debian/20261219T000000Z trixie main' > /etc/apt/sources.list \
 && apt-get -o Acquire::Retries=5 update -qq \
 && DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::Retries=5 install -y -qq --no-install-recommends \
      bash g++ gcc g++-mingw-w64-x86-64 gcc-mingw-w64-x86-64 meson ninja-build pkgconf python3 wine wine64 zip >/dev/null \
 && useradd -m -u 1000 build && mkdir /work && chown build /work
USER build
WORKDIR /work
ENV WINEDEBUG=-all
