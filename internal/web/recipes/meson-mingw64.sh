# DRED's recipe meson-mingw64 (spec 1.4.2). It runs in an empty folder holding
# src.tar.gz, the tagged source, and leaves release.zip, the built files. VERSION
# is the tag's version and FILES the files wanted. It is the one copy: the forge's
# workflow and ci/native both run it.
set -eu
cat > cross.txt <<'EOC'
[binaries]
c = 'x86_64-w64-mingw32-gcc'
cpp = 'x86_64-w64-mingw32-g++'
ar = 'x86_64-w64-mingw32-ar'
strip = 'x86_64-w64-mingw32-strip'
windres = 'x86_64-w64-mingw32-windres'
[host_machine]
system = 'windows'
cpu_family = 'x86_64'
cpu = 'x86_64'
endian = 'little'
EOC
sha256sum src.tar.gz
mkdir src
tar -xzf src.tar.gz -C src --strip-components=1
cd src
want=$(sed -n "s/^ *version *: *'\([^']*\)'.*/\1/p" meson.build | head -1)
[ "$want" = "$VERSION" ] || { echo "the tag says $VERSION but meson.build says $want"; exit 1; }
x86_64-w64-mingw32-gcc --version | head -1
# The project's own build type and flags stand: they are what its author tests.
meson setup build --cross-file ../cross.txt
meson compile -C build
meson test -C build --print-errorlogs
set -f
for f in $FILES; do [ -f "$f" ] || { echo "$f was not built"; exit 1; }; done
sha256sum $FILES
zip -X -q ../release.zip $FILES
cd ..
sha256sum release.zip
