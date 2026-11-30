# Ubuntu Release: From Main to APT

A successful `main` build prepares a release candidate. Running `./bin/publish <commit>` locally is the decision to send that candidate to APT users. See [Publish an Ubuntu Release](../README.md#publish-an-ubuntu-release) for the maintainer steps.

```mermaid
flowchart TD
    T[Merge to main] --> N[Run npm test on the merge commit]
    N -->|Fail| X[Stop before publication]
    N -->|Pass| S[Prepare the Debian source pair and SHA-256 hashes]
    S --> G[Store the tested inputs as a commit-specific Actions artifact]
    G -->|Maintainer runs ./bin/publish for that commit| P[Submit the tested pair using the local osc login]
    P --> A[OBS builds the package and publishes its signed APT index]
    A --> V[Verify the OBS source revision and exact signed APT binary]
```

**What is tested before publishing?** [Test and Prepare Ubuntu Release Sources](../.github/workflows/prepare-obs-source.yml) runs `npm test`, covering both Go and Node, before packaging the same Git revision. The [Debian package build](../debian/rules) also runs Go tests, but that does not replace the prepublication test gate.

**What goes to production?** The [local publisher](../bin/publish) selects the successful `main` push run for the requested commit and downloads its Debian `.dsc`, native `.tar.xz`, and checksum manifest. It checks the commit and both hashes before submitting those source bytes. Production OBS builds the `.deb`.

**When is the package available?** The local publisher checks the source hashes at the submitted OBS revision, then verifies the APT index signature using the key from [`omp-instance-control.sources`](../omp-instance-control.sources). The archive download must match both the SHA-256 in the signed index and the binary from that revision’s successful OBS build for Ubuntu 26.04 amd64. This proves which bytes APT serves, not that the installed package works; [release QA](../README.md#publish-an-ubuntu-release) checks that separately in fresh OMP processes.
