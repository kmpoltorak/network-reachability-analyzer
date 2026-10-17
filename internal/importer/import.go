package importer

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/kmpoltorak/network-reachability-analyzer/internal/model"
	"go.yaml.in/yaml/v3"
)

const MaxEndpoints = 10000

type Request struct {
	Format    string `json:"format"`
	Data      string `json:"data"`
	Hosts     string `json:"hosts"`
	Ports     string `json:"ports"`
	Cartesian bool   `json:"cartesian"`
	GroupID   string `json:"group_id"`
	PolicyID  string `json:"policy_id"`
}

type Problem struct {
	Row   int    `json:"row"`
	Error string `json:"error"`
}

type Preview struct {
	Endpoints  []model.Endpoint `json:"endpoints"`
	Errors     []Problem        `json:"errors"`
	Duplicates int              `json:"duplicates"`
}

func Parse(req Request) (Preview, error) {
	p := Preview{Endpoints: []model.Endpoint{}, Errors: []Problem{}}
	seen := map[string]bool{}
	add := func(row int, host, port, name string) {
		n, err := strconv.Atoi(strings.TrimSpace(port))
		if err != nil {
			p.Errors = append(p.Errors, Problem{row, "port must be an integer"})
			return
		}
		e := model.Endpoint{
			ID: model.ID(), Host: strings.TrimSpace(host), Port: n, Name: name,
			Enabled: true, GroupID: req.GroupID, PolicyID: req.PolicyID,
		}
		if err := e.Validate(); err != nil {
			p.Errors = append(p.Errors, Problem{row, err.Error()})
			return
		}
		key := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
		if seen[key] {
			p.Duplicates++
			return
		}
		seen[key] = true
		p.Endpoints = append(p.Endpoints, e)
	}
	if len(req.Data)+len(req.Hosts)+len(req.Ports) > 1<<20 {
		return p, errors.New("import exceeds 1 MiB")
	}
	switch req.Format {
	case "text":
		for i, line := range strings.Split(req.Data, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			host, port, err := net.SplitHostPort(line)
			if err != nil {
				p.Errors = append(p.Errors, Problem{i + 1, "expected host:port; bracket IPv6 addresses"})
				continue
			}
			add(i+1, host, port, "")
		}
	case "csv":
		r := csv.NewReader(strings.NewReader(req.Data))
		r.TrimLeadingSpace = true
		header, err := r.Read()
		if err != nil {
			return p, errors.New("CSV requires host,port header")
		}
		columns := map[string]int{}
		for i, name := range header {
			columns[strings.TrimSpace(name)] = i
		}
		if _, ok := columns["host"]; !ok {
			return p, errors.New("CSV requires host column")
		}
		if _, ok := columns["port"]; !ok {
			return p, errors.New("CSV requires port column")
		}
		for row := 2; ; row++ {
			fields, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				return p, fmt.Errorf("CSV row %d: %w", row, err)
			}
			name := ""
			if i, ok := columns["name"]; ok {
				name = fields[i]
			}
			add(row, fields[columns["host"]], fields[columns["port"]], name)
		}
	case "yaml":
		var document struct {
			Endpoints []struct {
				Host string `yaml:"host"`
				Port int    `yaml:"port"`
				Name string `yaml:"name"`
			} `yaml:"endpoints"`
		}
		decoder := yaml.NewDecoder(strings.NewReader(req.Data))
		decoder.KnownFields(true)
		if err := decoder.Decode(&document); err != nil {
			return p, fmt.Errorf("invalid YAML: %w", err)
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			return p, errors.New("expected one YAML document")
		}
		for i, e := range document.Endpoints {
			add(i+1, e.Host, strconv.Itoa(e.Port), e.Name)
		}
	case "cartesian":
		if !req.Cartesian {
			return p, errors.New("explicit cartesian=true is required for host/port products")
		}
		hosts, ports := strings.Fields(req.Hosts), strings.Fields(req.Ports)
		if len(hosts) == 0 || len(ports) == 0 || len(hosts) > MaxEndpoints/len(ports) {
			return p, errors.New("host/port product must contain 1..10000 endpoints")
		}
		row := 0
		for _, host := range hosts {
			for _, port := range ports {
				row++
				add(row, host, port, "")
			}
		}
	default:
		return p, errors.New("format must be text, csv, yaml or cartesian")
	}
	if len(p.Endpoints)+len(p.Errors) > MaxEndpoints {
		return p, errors.New("import exceeds 10000 rows")
	}
	return p, nil
}
