#!/bin/bash
# On a clean Linux runner, test the pipe, tty handoff and checks before sudo.
set -euo pipefail
export fixture
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture"/{packaging,cmd/firekeeper,bin}
cp packaging/install.sh "$fixture/packaging/"
render=$PWD/packaging/release/installer.sh
cd "$fixture"
openssl genpkey -algorithm ed25519 -out test.key
openssl pkey -in test.key -pubout -out cmd/firekeeper/release.pub
sh "$render" v1.2.3 >install.sh
bash -n install.sh
file="firekeeper-cli_1.2.3_linux_$(dpkg --print-architecture).deb"
echo package >"$file"
sha256sum "$file" >checksums.txt
openssl pkeyutl -sign -rawin -inkey test.key -in checksums.txt -out checksums.txt.sig
cat >bin/curl <<'EOF'
#!/bin/bash
set -eu
while [[ $1 != -o ]]; do shift; done
test "$3" = "https://github.com/kodykebab/firekeeper/releases/download/v1.2.3/$2"
cp "$fixture/$2" "$2"
EOF
cat >bin/sudo <<'EOF'
#!/bin/bash
echo "$*" >"$fixture/attempt"
exit 17
EOF
chmod +x bin/*
export PATH="$fixture/bin:$PATH"
run() {
    rm -f attempt
    status=0
    printf 'y\n' | timeout 10 script -qec 'cat install.sh | bash' /dev/null >output || status=$?
    if [[ "$1" == valid ]]; then
        [[ $status == 17 ]] && grep -Fq "install -y ./$file" attempt || { cat output; exit 1; }
    elif [[ $status == 0 || $status == 124 || -e attempt ]]; then
        cat output
        exit 1
    fi
}
run valid
echo damaged >>"$file"
run corrupt
sha256sum "$file" >checksums.txt
run unsigned
rm "$file"
run interrupted
