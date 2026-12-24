package cmdtree

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// BuildRequestFrom binds typed inputs to a fresh leaf without parsing argv.
// JSON numbers must come from a UseNumber decoder. Values are supplied under
// canonical flag names only, and omitted values keep their unchanged defaults.
func BuildRequestFrom(spec command.Spec, positional, tail []string, dashPos int, flags map[string]any) (command.Request, error) {
	var zero command.Request
	if dashPos != -1 && (dashPos != len(positional) || !hasAfterDashArg(spec)) || dashPos == -1 && len(tail) != 0 {
		return zero, fmt.Errorf("invalid command separator position")
	}
	cmd := &cobra.Command{Use: spec.Use, Args: argsValidator(spec)}
	if err := RegisterLeafFlags(cmd, spec); err != nil {
		return zero, err
	}
	known := map[string]command.FlagSpec{}
	for _, f := range spec.Flags {
		if !f.Hidden {
			known[f.Name] = f
		}
	}
	for name, v := range flags {
		f, ok := known[name]
		if !ok {
			return zero, fmt.Errorf("unknown flag %q", name)
		}
		values, err := flagStrings(f.Type, v)
		if err != nil {
			return zero, fmt.Errorf("invalid --%s: %w", name, err)
		}
		for _, value := range values {
			if err := cmd.Flags().Set(name, value); err != nil {
				return zero, err
			}
		}
	}
	if err := cmd.Args(cmd, positional); err != nil {
		return zero, err
	}
	req, err := BuildRequest(cmd, spec, positional)
	if err != nil {
		return zero, err
	}
	// GetStringArray round-trips via CSV and loses a single empty item.
	// Read explicit arrays directly without changing legacy argv parsing.
	for name := range flags {
		if known[name].Type == command.FlagStringArray {
			value := req.Flags[name]
			value.Strings = cmd.Flags().Lookup(name).Value.(pflag.SliceValue).GetSlice()
			value.Raw = value.Strings
			req.Flags[name] = value
		}
	}
	req.Args = append(req.Args, tail...)
	req.RawArgs = append([]string(nil), req.Args...)
	req.DashPos = dashPos
	return req, nil
}

func flagStrings(typ command.FlagType, v any) ([]string, error) {
	if typ == "" {
		typ = command.FlagString
	}
	switch typ {
	case command.FlagInt:
		switch n := v.(type) {
		case int:
			return []string{strconv.Itoa(n)}, nil
		case json.Number:
			if !json.Valid([]byte(n)) {
				break
			}
			if i, ok := ExactInt64(n); ok && int64(int(i)) == i {
				return []string{strconv.FormatInt(i, 10)}, nil
			}
		}
	case command.FlagBool:
		if b, ok := v.(bool); ok {
			return []string{strconv.FormatBool(b)}, nil
		}
	case command.FlagStringArray:
		switch a := v.(type) {
		case []string:
			if len(a) > 0 {
				return a, nil
			}
		case []any:
			out := make([]string, len(a))
			for i, x := range a {
				s, ok := x.(string)
				if !ok {
					return nil, fmt.Errorf("expected string items")
				}
				out[i] = s
			}
			if len(out) > 0 {
				return out, nil
			}
		}
	case command.FlagString:
		switch x := v.(type) {
		case string:
			return []string{x}, nil
		case []any:
			if x == nil {
				break
			}
			return jsonFlag(x)
		case map[string]any:
			if x == nil {
				break
			}
			return jsonFlag(x)
		}
	}
	return nil, fmt.Errorf("expected %s", typ)
}

func jsonFlag(v any) ([]string, error) {
	data, err := json.Marshal(v)
	return []string{string(data)}, err
}

// ExactInt64 shifts the decimal point of a valid JSON number without float
// rounding or allocating a power of ten proportional to an untrusted exponent.
func ExactInt64(number json.Number) (int64, bool) {
	raw := number.String()
	mantissa, exp, _ := strings.Cut(strings.ToLower(raw), "e")
	digits, negative := strings.CutPrefix(mantissa, "-")
	whole, frac, _ := strings.Cut(digits, ".")
	digits = strings.TrimLeft(whole+frac, "0")
	if digits == "" {
		return 0, true
	}
	shift := 0
	if exp != "" {
		n, err := strconv.ParseInt(exp, 10, 32)
		if err != nil {
			return 0, false
		}
		shift = int(n)
	}
	significant := strings.TrimRight(digits, "0")
	zeros := int64(shift) - int64(len(frac)) + int64(len(digits)-len(significant))
	if zeros < 0 || int64(len(significant))+zeros > 19 {
		return 0, false
	}
	if negative {
		significant = "-" + significant
	}
	n, err := strconv.ParseInt(significant+strings.Repeat("0", int(zeros)), 10, 64)
	return n, err == nil
}
