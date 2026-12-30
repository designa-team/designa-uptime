// Command monitor provides operator access to the private DynamoDB catalog.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/designa-team/designa-uptime/internal/endpoints"
)

const usage = `Uso de monitor sites
  list [--group UPA] [--node nodo-01] [--json]
  seed [--file seed/sites.json] [--dry-run]
  add --name NOMBRE --url URL --group GRUPO [--slug ID] [opciones]
  update SLUG [opciones]
  enable SLUG
  disable SLUG

Opciones de add y update
  --name, --url, --group, --node-name (privado), --node-alias (público),
  --order, --timeout-seconds (1 a 30), --max-attempts (1 a 3), --method GET
La salida de list contiene datos internos. No la publiques.
`

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || (args[0] == "sites" && (len(args) == 1 || args[1] == "--help")) {
		_, err := fmt.Fprint(out, usage)
		return err
	}
	if len(args) < 2 || args[0] != "sites" {
		return fmt.Errorf("%s", usage)
	}
	cmd, args := args[1], args[2:]
	if cmd == "seed" {
		return seed(ctx, args, out)
	}
	if cmd != "list" && cmd != "add" && cmd != "update" && cmd != "disable" && cmd != "enable" {
		return fmt.Errorf("%s", usage)
	}
	cat, err := open(ctx)
	if err != nil {
		return err
	}
	return manage(ctx, cat, cmd, args, out)
}

func open(ctx context.Context) (*endpoints.Catalog, error) {
	region := os.Getenv("AWS_REGION")
	if region == "" {
		region = "mx-central-1"
	}
	table := os.Getenv("TABLE_NAME")
	if table == "" {
		table = "designa-uptime-endpoints"
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, err
	}
	return endpoints.New(dynamodb.NewFromConfig(cfg), table), nil
}

func flags(cmd string) *flag.FlagSet {
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

func parse(f *flag.FlagSet, args []string) error {
	if err := f.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if f.NArg() != 0 {
		return fmt.Errorf("argumento inesperado %q", f.Arg(0))
	}
	return nil
}

func seed(ctx context.Context, args []string, out io.Writer) error {
	f := flags("seed")
	file := f.String("file", "seed/sites.json", "")
	dry := f.Bool("dry-run", false, "")
	if err := parse(f, args); err != nil {
		return err
	}
	fd, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer fd.Close()
	var sites []endpoints.Site
	decoder := json.NewDecoder(fd)
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&sites); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF || len(sites) == 0 {
		return fmt.Errorf("se esperaba una única lista de sitios no vacía")
	}
	if err = endpoints.Validate(sites); err != nil {
		return err
	}
	if *dry {
		_, err = fmt.Fprintf(out, "%d sitios válidos. No se consultó AWS.\n", len(sites))
		return err
	}
	cat, err := open(ctx)
	if err != nil {
		return err
	}
	n, err := cat.Seed(ctx, sites)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%d sitios creados, %d existentes sin cambios.\n", n, len(sites)-n)
	return err
}

type catalog interface {
	List(context.Context) ([]endpoints.Site, error)
	Add(context.Context, endpoints.Site) error
	Update(context.Context, string, func(*endpoints.Site) error) error
}

func manage(ctx context.Context, cat catalog, cmd string, args []string, out io.Writer) error {
	if cmd == "list" {
		return list(ctx, cat, args, out)
	}
	if cmd == "add" {
		s := endpoints.Site{PK: endpoints.Partition, Method: "GET", Enabled: true, MaxAttempts: 3, TimeoutSeconds: 30}
		if err := edit(&s, cmd, args); err != nil {
			return err
		}
		if s.Slug == "" {
			s.Slug = slugify(s.Name)
		}
		if err := s.Validate(); err != nil {
			return err
		}
		if err := cat.Add(ctx, s); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "Sitio %s creado.\n", s.Slug)
		return err
	}
	if len(args) == 0 || (cmd == "update" && len(args) < 2) || (cmd != "update" && len(args) != 1) {
		return fmt.Errorf("%s", usage)
	}
	err := cat.Update(ctx, args[0], func(s *endpoints.Site) error {
		if cmd == "update" {
			return edit(s, cmd, args[1:])
		}
		s.Enabled = cmd == "enable"
		return nil
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Sitio %s actualizado.\n", args[0])
	return err
}

func edit(s *endpoints.Site, cmd string, args []string) error {
	f := flags(cmd)
	if cmd == "add" {
		f.StringVar(&s.Slug, "slug", "", "")
	}
	f.StringVar(&s.Name, "name", s.Name, "")
	f.StringVar(&s.URL, "url", s.URL, "")
	f.StringVar(&s.Group, "group", s.Group, "")
	f.StringVar(&s.NodeName, "node-name", s.NodeName, "")
	f.StringVar(&s.NodeAlias, "node-alias", s.NodeAlias, "")
	f.StringVar(&s.Method, "method", s.Method, "")
	f.IntVar(&s.Order, "order", s.Order, "")
	f.IntVar(&s.MaxAttempts, "max-attempts", s.MaxAttempts, "")
	f.IntVar(&s.TimeoutSeconds, "timeout-seconds", s.TimeoutSeconds, "")
	return parse(f, args)
}

func slugify(name string) string {
	lower := strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n").Replace(strings.ToLower(name))
	words := strings.FieldsFunc(lower, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9')
	})
	return strings.Join(words, "-")
}

func list(ctx context.Context, cat catalog, args []string, out io.Writer) error {
	f := flags("list")
	group, node := f.String("group", "", ""), f.String("node", "", "")
	asJSON := f.Bool("json", false, "")
	if err := parse(f, args); err != nil {
		return err
	}
	all, err := cat.List(ctx)
	if err != nil {
		return err
	}
	sites := make([]endpoints.Site, 0, len(all))
	for _, s := range all {
		if *group != "" && !strings.EqualFold(s.Group, *group) {
			continue
		}
		if *node != "" && !strings.EqualFold(s.NodeAlias, *node) && !strings.EqualFold(s.NodeName, *node) {
			continue
		}
		sites = append(sites, s)
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(sites)
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "GRUPO\tSLUG\tSITIO\tALIAS\tSERVIDOR\tACTIVO\tURL")
	for _, s := range sites {
		alias := s.NodeAlias
		if alias == "" {
			alias = "Sin asignar"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%t\t%s\n", s.Group, s.Slug, s.Name, alias, s.NodeName, s.Enabled, s.URL)
	}
	return w.Flush()
}
