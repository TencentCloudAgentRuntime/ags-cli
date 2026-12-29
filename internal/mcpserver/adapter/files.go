package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"unicode/utf8"

	js "github.com/google/jsonschema-go/jsonschema"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/fsguard"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const upload = "instance.file.upload"
const download = "instance.file.download"

func fileTool(id string) bool { return id == upload || id == download }

func fileSchema(schema *js.Schema, id string) {
	props := schema.Properties
	props["local_path"] = &js.Schema{Type: "string", MinLength: js.Ptr(1), Description: "Absolute path under a directory authorized with --allow-dir."}
	props["encoding"] = &js.Schema{Type: "string", Enum: []any{"utf8", "base64"}, Description: "Inline only. Defaults to utf8."}
	mode := "content"
	if id == upload {
		props["content"] = &js.Schema{Type: "string", Description: "Inline bytes (up to 2 MiB) instead of a local file (up to 32 MiB)."}
	} else {
		mode = "inline"
		props["inline"] = &js.Schema{Type: "boolean", Enum: []any{true}, Description: "Return up to 2 MiB inline instead of saving up to 64 MiB locally."}
		props["overwrite"] = &js.Schema{Type: "boolean", Description: "Replace an existing local file. Defaults to false."}
	}
	present := func(key string) *js.Schema { return &js.Schema{Required: []string{key}} }
	inline, local := present(mode), present("local_path")
	inline.Not = &js.Schema{AnyOf: []*js.Schema{present("local_path")}}
	if id == download {
		inline.Not.AnyOf = append(inline.Not.AnyOf, present("overwrite"))
	}
	local.Not = &js.Schema{AnyOf: []*js.Schema{present(mode), present("encoding")}}
	schema.OneOf = []*js.Schema{inline, local}
}

func localError(err error) error {
	var cli *output.CLIError
	if errors.As(err, &cli) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return output.NewError(failure.InvalidLocalPath, "local transfer failed: "+err.Error(), "Check the authorized path, file size and overwrite setting.")
}

// Classify source errors before io.Copy merges them with local write errors.
type downloadReader struct {
	io.Reader
	classify func(error) *output.CLIError
}

func (r downloadReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == nil || err == io.EOF {
		return n, err
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = &net.OpError{Op: "read", Net: "http", Err: err}
	}
	return n, r.classify(err)
}

func fileBuilder(id string, args map[string]any, g *fsguard.Guard) func(command.Deps) (command.Runtime, error) {
	return func(deps command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
			instanceID, remote := args["instance_id"].(string), args["remote_path"].(string)
			path, local := args["local_path"].(string)
			encoding, ok := args["encoding"].(string)
			if !ok {
				encoding = "utf8"
			}
			var file fsguard.Path
			data := map[string]any{"Path": remote}
			if local {
				var err error
				file, err = g.Resolve(path)
				if err != nil {
					return nil, localError(err)
				}
				data["LocalPath"] = path
			}
			if id == upload {
				var b []byte
				if local {
					var err error
					b, err = file.Read()
					if err != nil {
						return nil, localError(err)
					}
				} else {
					content := args["content"].(string)
					if encoding == "base64" {
						var err error
						b, err = base64.StdEncoding.Strict().DecodeString(content)
						if err != nil {
							return nil, invalid("invalid base64 content")
						}
					} else {
						b = []byte(content)
					}
					if len(b) > fsguard.InlineLimit {
						return nil, fsguard.TooLarge()
					}
				}
				info, err := instance.Upload(ctx, req, deps, instanceID, remote, bytes.NewReader(b))
				if err != nil {
					return nil, err
				}
				data["Operation"], data["Size"], data["Path"] = "upload", len(b), info.Path
				return &command.Result{Data: data}, nil
			}
			var target *fsguard.WriteTarget
			if local {
				var err error
				target, err = file.PrepareWrite(args["overwrite"] == true)
				if err != nil {
					return nil, localError(err)
				}
				defer func() { _ = target.Close() }()
			}
			if err := deps.Config.Validate(); err != nil {
				return nil, err
			}
			return instance.Download(ctx, req, deps, instanceID, remote, func(r io.Reader) (*command.Result, error) {
				data["Operation"] = "download"
				r = downloadReader{r, deps.Classify}
				if local {
					size, err := target.Write(ctx, r)
					if err != nil {
						return nil, localError(err)
					}
					data["Size"] = size
				} else {
					b, err := fsguard.ReadLimited(r, fsguard.InlineLimit)
					if err != nil {
						return nil, err
					}
					data["Encoding"], data["Size"] = encoding, len(b)
					if encoding == "base64" {
						data["Content"] = base64.StdEncoding.EncodeToString(b)
					} else {
						if !utf8.Valid(b) {
							return nil, invalid("invalid UTF-8, request base64 encoding")
						}
						data["Content"] = string(b)
					}
				}
				return &command.Result{Data: data}, nil
			})
		})}, nil
	}
}
