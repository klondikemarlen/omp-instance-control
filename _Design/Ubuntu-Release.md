# Ubuntu Release: From Main to APT

Running `./bin/publish` from a reviewed release checkout tests, packages, submits and verifies that release. See [Publish an Ubuntu Release](../README.md#publish-an-ubuntu-release) for requirements and retry instructions.

```mermaid
flowchart TD
    T[Run bin/publish] --> C[Verify selected commit on upstream main]
    C --> N[Test that commit in a local Ubuntu builder]
    N -->|Fail| X[Stop before submission]
    N -->|Pass| S[Prepare and check the Debian source pair]
    S --> P[Submit the tested pair using the local osc login]
    P --> A[OBS builds the package and publishes its signed APT index]
    A --> V[Verify the OBS source revision and exact signed APT binary]
```

**What is tested before publishing?** The local builder runs the project’s test target on the selected commit before packaging it. [GitHub CI](../.github/workflows/test-main.yml) provides independent feedback but does not supply release files.

**What goes to production?** The [local publisher](../bin/publish) checks the commit and both SHA-256 hashes in the builder’s manifest, then submits the `.dsc` and `.tar.xz` to OBS. OBS builds the `.deb` and signs the repository index APT uses to authenticate it.

**When is the package available?** The local publisher checks the source hashes at the submitted OBS revision, then verifies the APT index signature using the key from [`omp-instance-control.sources`](../omp-instance-control.sources). The archive download must match both the SHA-256 in the signed index and the binary from that revision’s successful OBS build for Ubuntu 26.04 amd64. This proves which bytes APT serves, not that the installed package works; [release QA](../README.md#publish-an-ubuntu-release) checks that separately in fresh OMP processes.
