# Make a release

The workflow [release.yml](../.github/workflows/release.yml) keeps a pull request with the title `chore(release)` open. It has the next version and the list of changes since the last release, and each change on `main` updates it. The merge of this pull request builds the packages, signs their checksums and publishes the release.

- The subjects of the commits make the list and the version. A `feat` raises the second number, and a `fix` or a `perf` the third. Other commits do not appear.
- The release workflow writes `CHANGELOG.md` and starts CI on `release/next`. Changes to that file alone skip automatic pull request checks. If CI is missing on the release request, run `gh workflow run ci.yml --ref release/next`.
- Look at the list before you merge. You can edit the notes on GitHub after the release.
- When the run fails, start it again. Nobody sees a release before all its files are there.

## Guided installer

The release job renders `packaging/install.sh` with the version and public key, signs the script separately and uploads it and its signature to the draft. Before publishing, the job checks the script syntax. After publication, verify the script and try [guided installation](guide/installation.md) on a fresh host.

## The release key

Each `fk` contains the public key [release.pub](../cmd/firekeeper/release.pub) and refuses a download without a signature of the private one. Create the pair once, on your own computer. This needs OpenSSL 3, and `openssl version` shows yours:

```sh
umask 077
openssl genpkey -algorithm ed25519 -out ~/firekeeper-release.key
openssl pkey -in ~/firekeeper-release.key -pubout -out cmd/firekeeper/release.pub
gh secret set RELEASE_KEY --env release <~/firekeeper-release.key
```

Commit `release.pub`. Save the private key in a password manager, and then delete the file.

- **You lose the private key:** `fk upgrade` cannot download any later release. Users then install the next `fk` by hand.
- **Somebody else gets it:** they can sign packages that `fk` accepts, but they still need a way to publish them. Create a new pair, publish a release with the new public key, and tell the users to install it by hand.

Only a workflow on `main` can use the environment `release`, which has the key. A person who can merge into `main` can therefore use the key. Give this right only to people that you trust with every host of every user.

## Make a test version

Start the workflow by hand on `main`, or run `gh workflow run release.yml`. It publishes a version such as `v0.5.0-test.7`, marked as a pre-release. Install its `firekeeper-cli` on your computer and run `fk upgrade` on a test cluster. Other users do not get it as the latest version.

## What a release needs

The repository must be public, because `fk upgrade` downloads without an account. The workflow also pushes the image of the controller to `ghcr.io` before the release appears. The signature does not cover this image.
