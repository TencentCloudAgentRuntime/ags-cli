# Custom Container Images and Cloud Debugging

Fetch `https://dl.tencentags.com/agr-docs/zh/llms.txt` for full Dockerfile walkthroughs and `agr schema tool.create -o json` (or `agr tool create --generate-skeleton`) for exact request fields.

## Image Build and Entrypoint Invariants

- **Build for `linux/amd64`**: always pass `--platform=linux/amd64` when building on Apple Silicon or ARM hosts; ARM64 images fail at container start.
- **Embed `/usr/bin/envd` for management**: copy the executable into business images (`COPY --from=ccr.ccs.tencentyun.com/ags-image/envd:v0.5.14 --chmod=755 /usr/bin/envd /usr/bin/envd`), start it listening on TCP `49983`, and declare port `49983` in `CustomConfiguration.Ports` whenever using `agr` exec/login/file or E2B SDK.
- **Always specify `CustomConfiguration.Command`**: AGS rejects `ToolType: custom` without an explicit `Command`, even if the image defines `CMD` or `ENTRYPOINT`.
- **Keep `Args` tokenized**: pass each argument as a separate array item (for example `["-l", "-c", "/usr/bin/envd > /tmp/envd.log 2>&1 & exec <app>"]`); merging `-l -c "..."` into a single array element breaks startup.
- **Keep PID 1 alive**: when launching both `envd` and a business process, background `envd` and `exec` the foreground server. If the foreground command exits immediately, creation fails with `FailedOperation.ContainerStart`.
- **Pin image tags and users**: include an explicit tag or `@sha256` digest in `CustomConfiguration.Image`. `envd` resolves command and file users from `/etc/passwd` and requires existing working directories; run `envd` as `root` when operations require `chown` or multiple users. For large images, preheat with `agr pre-cache-image-task create`.

## Registry Authentication and `RoleArn`

- Match `CustomConfiguration.ImageRegistryType` to the source registry: `enterprise` (TCR Enterprise), `personal` (CCR Personal), or `system` (allowlisted system images).
- Private `enterprise` and `personal` registries require `RoleArn` on the tool with registry pull permissions. Omitting it fails validation; invalid registry credentials or missing pull grants fail with `AuthFailure.Registry`—inspect the CAM role and registry permissions via `agr explain AuthFailure.Registry` rather than running `agr doctor`.

## Health Probe Traps

- **`Probe.SuccessThreshold` must equal `1`**: any other value is rejected at validation time.
- **Match probe port and bind address**: `Probe.HttpGet.Port` must match a declared entry in `CustomConfiguration.Ports`, and the target process must listen on `0.0.0.0` (or `127.0.0.1:49983/health` for `envd`).
- **Size startup budgets realistically**: keep `ReadyTimeoutMs`, `ProbePeriodMs`, and `FailureThreshold` large enough for cold starts so slow initializers do not trip `FailedOperation.ContainerProbe`.

## Cloud Debugging with `agr instance debug`

When a custom tool fails startup (`FailedOperation.ContainerStart`) or probes (`FailedOperation.ContainerProbe`), reproduce inside the same image, environment, network, and mounts without guessing:

1. Verify prerequisites: the source tool must have `RoleArn` configured (required for the injected `/envd` image mount) and must not already define mount name `envd` or mount path `/envd`.
2. Launch a debug instance—the JSON output directly returns `ToolId`, `InstanceId`, `SourceCommand`, `SourceArgs`, `SourceProbe`, a ready-to-run `Connection.Exec` command, and ordered `CleanupCommands`:
   ```bash
   agr instance debug --tool-id <tool-id> --timeout 30m -o json
   ```
3. Inspect `SourceCommand`, `SourceArgs`, and `SourceProbe` from the result (or via `agr tool get <tool-id> -o json`), then run the suggested `Connection.Exec` command inside the debug instance to see real stderr and exit codes (default user `user` and `/bin/bash` automatically fall back to `root` and `/bin/sh` on minimal images unless `--user` is explicitly set):
   ```bash
   agr instance exec <debug-instance-id> -- <original-command...>
   ```
   Use `agr instance login <debug-instance-id>` for interactive inspection, and curl `http://127.0.0.1:<port><path>` from inside the container to verify health probes directly.
4. Execute the returned `CleanupCommands` in order when done:
   ```bash
   agr instance delete <debug-instance-id> --yes --wait
   agr tool delete <debug-tool-id> --yes --wait
   ```

## No-Shell, `distroless`, and `scratch` Boundary

`agr instance debug` relies on `/envd` launching commands inside the container, which requires a POSIX shell (`/bin/sh`) or compatible userland. For `scratch` or `distroless` images without a shell:

- Reproduce startup exits and probe responses locally with `docker run --platform=linux/amd64`.
- Attach CLS logging (`LogConfiguration.CLSConfig` on a `PUBLIC` or `VPC` custom tool) to capture container stdout/stderr in cloud runs.
