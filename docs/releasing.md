# Releasing

For maintainers. A release is cut by pushing a tag; GitHub Actions builds and publishes
everything from it.

## What a tag publishes

Pushing `vX.Y.Z` runs [`.github/workflows/release.yml`](../.github/workflows/release.yml):

| Job | Publishes |
| --- | --- |
| Binaries | A GitHub release with `tcplens_X.Y.Z_linux_{amd64,arm64}.tar.gz`, the kubectl plugin as `kubectl-tcplens_X.Y.Z_{linux,darwin,windows}_{amd64,arm64}` archives with its krew manifest `tcplens.yaml`, SBOMs, `checksums.txt` and its cosign signature, and a changelog grouped by commit type ([`.goreleaser.yaml`](../.goreleaser.yaml)) |
| Image | `ghcr.io/mehdi124/tcplens:vX.Y.Z`, `:vX.Y` and `:latest` for amd64 and arm64, with an SBOM and provenance, signed with cosign |
| Helm chart | Chart version `X.Y.Z` (also the appVersion) pushed to `oci://ghcr.io/mehdi124/charts/tcplens`, attached to the release and added to the chart repository on the `gh-pages` branch |

The chart version is taken from the tag; `Chart.yaml` in the repository does not need a bump.
Tags with a suffix (`v0.2.0-rc.1`) are marked as pre-releases.

## One-time setup

1. **GitHub Pages**: Settings → Pages → deploy from the `gh-pages` branch, root folder. The
   branch is created by the first release, so enable Pages right after it.
2. **Package visibility**: after the first release, make the `tcplens` image and the
   `charts/tcplens` package public under the owner's Packages settings, and link them to this
   repository.
3. **Repository page**: add the description and topics, and upload
   [`docs/assets/social-preview.png`](./assets/social-preview.png) under Settings → General →
   Social preview (it is generated from `social-preview.svg`; the upload has no API):

   ```bash
   gh repo edit --description "eBPF-powered TCP latency and retransmit metrics for every Kubernetes pod" \
     --homepage "https://github.com/mehdi124/tcplens#readme" \
     --add-topic ebpf,kubernetes,prometheus,grafana,tcp,networking,observability,monitoring,golang,helm-chart
   ```

4. **Artifact Hub**: once the chart repository is live, add it on
   [artifacthub.io](https://artifacthub.io) (Control Panel → Add repository → Helm charts, URL
   `https://mehdi124.github.io/tcplens`). Paste the repository ID it shows into
   [`deploy/helm/artifacthub-repo.yml`](../deploy/helm/artifacthub-repo.yml) as
   `repositoryID: <id>`; the next release publishes that file next to `index.yaml`, which earns
   the Verified Publisher badge. Then add the Artifact Hub badge to the README.

5. **krew**: after the first release, submit the attached `tcplens.yaml` to
   [krew-index](https://github.com/kubernetes-sigs/krew-index) as `plugins/tcplens.yaml`
   (see its contributing guide; test it first with
   `kubectl krew install --manifest=tcplens.yaml`). Later versions are bumped there by a pull
   request with the new manifest, or by the krew-release-bot.

Chart metadata for Artifact Hub (category, image, links) is in the `artifacthub.io/*`
annotations of `Chart.yaml`; the release workflow sets the image tag to the released version and
marks suffixed tags as pre-releases.

## Cutting a release

1. Make sure `main` is green in CI.
2. Tag and push:

   ```bash
   git switch main && git pull
   git tag -a v0.1.0 -m "v0.1.0"
   git push origin v0.1.0
   ```

3. Watch the Release workflow. When it finishes, check:

   ```bash
   helm repo add tcplens https://mehdi124.github.io/tcplens && helm repo update
   helm search repo tcplens --versions | head -3
   cosign verify ghcr.io/mehdi124/tcplens:v0.1.0 \
     --certificate-identity-regexp '^https://github.com/mehdi124/tcplens/' \
     --certificate-oidc-issuer https://token.actions.githubusercontent.com
   ```

4. Edit the release notes on GitHub if the generated changelog needs context.

## Trying it locally

```bash
goreleaser check
goreleaser release --snapshot --clean --skip=sign,sbom,publish
make image-all
```

## If a release fails

Fix the problem on `main`, delete the tag and the draft or partial GitHub release, and tag
again. Images already pushed under the tag are overwritten by the new run. Never move a tag
whose release was already published: release a new patch version instead.
