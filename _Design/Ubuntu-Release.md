# Ubuntu Release: From Tag to APT

A new stable `vX.Y.Z` tag on the reviewed `main` history starts the release. It must match the version in the tagged `debian/changelog`. There is no separate staging build or manual publication trigger. See [Publish an Ubuntu Release](../README.md#publish-an-ubuntu-release) for the maintainer steps.

```mermaid
flowchart TD
    T[Push a new stable tag from main] --> N[Run npm test in the exact tagged checkout]
    N -->|Fail| X[Stop before publication]
    N -->|Pass| S[Prepare the Debian source pair and SHA-256 hashes]
    S --> G[Verify tag and source provenance, attach ubuntu-source.tar]
    G --> P[Submit the exact source pair to production OBS]
    P --> A[OBS builds the package and publishes its signed APT index]
    A --> V[Verify the OBS source revision and exact signed APT binary]
```

**What is tested before publishing?** [Test and Prepare Ubuntu Release Sources](../.github/workflows/prepare-obs-source.yml) runs `npm test`, covering both Go and Node, before packaging the same Git revision. The [Debian package build](../debian/rules) also runs Go tests, but that does not replace the prepublication test gate.

**What goes to production?** [Publish Ubuntu Release](../.github/workflows/publish-ubuntu-release.yml) uses the successful tag run’s source pair: a Debian `.dsc` and its native `.tar.xz`. It checks the producer run, tag, source commit, and SHA-256 hashes before handing those bytes to OBS. The GitHub Release asset is the source pair, not a `.deb`; production OBS builds the binary from those inputs.

**When is the package available?** The workflow checks the source hashes at the production OBS revision, then verifies the APT index signature using the key from [`omp-instance-control.sources`](../omp-instance-control.sources). The archive download must match both the SHA-256 in the signed index and the binary from that revision’s successful OBS build for Ubuntu 26.04 amd64. A GitHub Release or completed OBS build is not sufficient. This proves which bytes APT serves, not that the installed package works; [release QA](../README.md#publish-an-ubuntu-release) checks that separately in fresh OMP processes.
