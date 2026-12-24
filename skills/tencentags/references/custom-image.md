# Custom container images and cloud debugging

Fetch `https://dl.tencentags.com/agr-docs/zh/llms.txt` for full Dockerfile walkthroughs and run `agr schema tool.create -o json` (or `agr tool create --generate-skeleton`) for exact request fields.

## Image build and entrypoint rules

- **Build for `linux/amd64`**. Pass `--platform=linux/amd64` when building on Apple Silicon or ARM hosts. ARM64 images fail during image preheating and container startup. Verify the image architecture with `docker manifest inspect <image>` or `docker image inspect <image> --format '{{.Os}}/{{.Architecture}}'`.
- **Embed `/usr/bin/envd` for runtime management**. Copy the binary into business images (`COPY --from=ccr.ccs.tencentyun.com/ags-image/envd:0.5.14-oci@sha256:43c08fd82898943f93f551d9ccb0cd1792d45d5ae4e315f9146e69efe216f27d --chmod=755 /usr/bin/envd /usr/bin/envd`), start it on TCP `49983`, and declare port `49983` in `CustomConfiguration.Ports` when using `agr` exec/login/file or E2B SDK.
- **Specify `CustomConfiguration.Command`**. AGS requires an explicit `Command` on `ToolType: custom`, even when the image defines `CMD` or `ENTRYPOINT`.
- **Keep `Args` tokenized**. Pass each argument as a separate array element (for example `["-l", "-c", "/usr/bin/envd > /tmp/envd.log 2>&1 & exec <app>"]`). Merging flags and scripts into one element breaks startup.
- **Keep PID 1 alive**. Background `envd` and `exec` the foreground server. If the foreground command exits immediately, creation fails with `FailedOperation.ContainerStart`.
- **Pin tags and users**. Include an explicit tag or `@sha256` digest in `CustomConfiguration.Image`. `envd` resolves users from `/etc/passwd` and requires existing working directories. Run `envd` as `root` when commands require `chown` or multiple users.
- **Preheat large images**. Run `agr pre-cache-image-task create` before scaling out large custom images. For preheating failures, follow [triage.md](triage.md).

## Registry authentication and `RoleArn`

- Check `agr schema tool.create -o json` or `agr schema pre-cache-image-task.create -o json` for supported `ImageRegistryType` values for each API, and match the value to the source registry.
- Private `enterprise` and `personal` registries require a tool-level `RoleArn` with registry pull permissions. On `AuthFailure.Registry`, check `agr explain AuthFailure.Registry -o json` and verify the CAM role and registry pull policy.

## Health probes

- **Set `Probe.SuccessThreshold` to `1`**. Any other value fails validation.
- **Match port and bind address**. `Probe.HttpGet.Port` must match a declared entry in `CustomConfiguration.Ports`, and the target process must listen on `0.0.0.0` (or `127.0.0.1:49983/health` for `envd`).
- **Size startup budgets for cold starts**. Set `ReadyTimeoutMs`, `ProbePeriodMs`, and `FailureThreshold` high enough so slow initializers do not fail with `FailedOperation.ContainerProbe`.

## Cloud debugging with `agr instance debug`

When a custom tool fails startup (`FailedOperation.ContainerStart`) or probes (`FailedOperation.ContainerProbe`), reproduce inside the same image, environment, network, and mounts:

1. **Check prerequisites**. The source tool must have `RoleArn` configured for the injected `/envd` image mount, and it must not define mount name `envd` or mount path `/envd`.
2. **Start a debug instance**. JSON output returns `ToolId`, `InstanceId`, `SourceCommand`, `SourceArgs`, `SourceProbe`, a runnable `Connection.Exec` command, and ordered `CleanupCommands`:
   ```bash
   agr instance debug --tool-id <tool-id> --timeout 30m -o json
   ```
3. **Inspect and reproduce**. Review `SourceCommand`, `SourceArgs`, and `SourceProbe` (or run `agr tool get <tool-id> -o json`), then run `Connection.Exec` inside the debug instance to see real stderr and exit codes:
   ```bash
   agr instance exec <debug-instance-id> -- <original-command...>
   ```
   Use `agr instance login <debug-instance-id>` for interactive inspection, and curl `http://127.0.0.1:<port><path>` inside the container to test health probes directly.
4. **Clean up in order**. Run `CleanupCommands` when done:
   ```bash
   agr instance delete <debug-instance-id> --yes --wait
   agr tool delete <debug-tool-id> --yes --wait
   ```

## No-shell, `distroless`, and `scratch` images

`agr instance debug` runs commands through `/envd`, which requires a POSIX shell (`/bin/sh`) or compatible userland. For `scratch` or `distroless` images without a shell:

- Reproduce startup exits and probe responses locally with `docker run --platform=linux/amd64`.
- Attach CLS logging (`LogConfiguration.CLSConfig` on a `PUBLIC` or `VPC` custom tool) to capture container stdout and stderr in cloud runs.
