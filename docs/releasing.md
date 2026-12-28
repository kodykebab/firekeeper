# Make a release

A tag `v*` starts the workflow [release.yml](../.github/workflows/release.yml). It builds the packages, signs their checksums and creates a draft of a release on GitHub. Nobody can download a draft, so you check it before you publish it.

## The release key

Each `fk` contains the public key [release.pub](../cmd/firekeeper/release.pub) and refuses a download without a signature of the private one. Create the pair once, on your own computer. This needs OpenSSL 3, and `openssl version` shows yours:

```sh
umask 077
openssl genpkey -algorithm ed25519 -out ~/firekeeper-release.key
openssl pkey -in ~/firekeeper-release.key -pubout -out cmd/firekeeper/release.pub
gh secret set RELEASE_KEY <~/firekeeper-release.key
```

Commit `release.pub`. Save the private key in a password manager, and then delete the file.

- **You lose the private key:** `fk upgrade` cannot download any later release. Users then install the next `fk` by hand.
- **Somebody else gets it:** they can sign packages that `fk` accepts, but they still need a way to publish them. Create a new pair, publish a release with the new public key, and tell the users to install it by hand.

A person who can push to this repository can use the key through a changed workflow. Give this right only to people that you trust with every host of every user.

## Steps

1. Wait until CI is green for the commit.
2. Create the tag and push it:

   ```sh
   git tag v0.3.0
   git push origin v0.3.0
   ```

3. Look at the draft on GitHub, write the notes and publish it.
4. Run `fk upgrade` with the new version on a test cluster.

The repository must be public, because `fk upgrade` downloads without an account. The workflow also pushes the image of the controller to `ghcr.io` before you publish the draft. The signature does not cover this image.
