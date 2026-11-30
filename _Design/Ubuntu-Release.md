# Ubuntu Release: From Tag to APT

`ubuntu-release-test` is **staging**, not UAT (user acceptance testing). It is the name of the GitHub environment that gives the staging job a token to trigger one unpublished Open Build Service (OBS) package. The environment does not run tests itself, and its token cannot publish to production.

```mermaid
flowchart TD
    T[Stable version tag on reviewed main] --> S[Prepare tagged Debian sources]
    M[Manual replay from main] --> S
    S --> G[Attach source pair to GitHub Release]
    G --> B[Unpublished OBS staging build]
    B --> V{Source hashes match and build passed?}
    V -->|No| X[Stop before production]
    V -->|Yes| E{Triggered by tag push?}
    E -->|No| Y[Staging replay ends]
    E -->|Yes| P[Submit same sources to production OBS]
    P --> A[Build package and publish signed APT index]
    A --> C[Verify signed index and downloaded binary against OBS build]
```

**Which tests run?** The [Debian build rules](../debian/rules) specify `go test ./...` for the package build's test phase. That is narrower than the project's [`npm test`](../Makefile), which runs both Go and Node tests. The [release workflow](../.github/workflows/stage-ubuntu-release.yml) does not gate publication on the Node suite or a human trying the installed package. Checking the signed index and binary verifies what users can download, not how it behaves after installation.

**What gets promoted?** The `.dsc` and source tarball, not the staging binary. Production rebuilds those same inputs. A GitHub Release with source files can therefore exist before an Ubuntu update is available. A successful staging build alone never means the package is in APT.
