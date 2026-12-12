// Package pp talks to the optional PP-Structure table backend (a Python daemon
// that runs SLANet_plus). It is only started when the user opts in: the core
// binary stays dependency-free.
package pp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"time"
)

// Table is one recognised table.
type Table struct {
	BBox [4]float64 `json:"bbox"`
	HTML string     `json:"html"`
}

type request struct {
	PDF   string  `json:"pdf"`
	Page  int     `json:"page"`
	Scale float64 `json:"scale"`
}

type response struct {
	Tables []Table `json:"tables"`
	Sec    float64 `json:"sec"`
	Error  string  `json:"error"`
}

// Client is a running daemon process.
type Client struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

// Start launches the daemon.
func Start(python, script string) (*Client, error) {
	cmd := exec.Command(python, script)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Client{cmd: cmd, stdin: in, stdout: bufio.NewReaderSize(out, 1<<20)}, nil
}

// Recognize returns the tables on one page.
func (c *Client) Recognize(pdf string, page int, timeout time.Duration) ([]Table, error) {
	req, _ := json.Marshal(request{PDF: pdf, Page: page, Scale: 2.0})
	if _, err := c.stdin.Write(append(req, '\n')); err != nil {
		return nil, err
	}
	type result struct {
		resp response
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := c.stdout.ReadBytes('\n')
		if err != nil {
			ch <- result{err: err}
			return
		}
		var r response
		if err := json.Unmarshal(line, &r); err != nil {
			ch <- result{err: err}
			return
		}
		ch <- result{resp: r}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		if r.resp.Error != "" {
			return nil, fmt.Errorf("pp backend: %s", r.resp.Error)
		}
		return r.resp.Tables, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("pp backend timeout after %s", timeout)
	}
}

// Close stops the daemon.
func (c *Client) Close() {
	if c.stdin != nil {
		_, _ = c.stdin.Write([]byte("{\"cmd\":\"quit\"}\n"))
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	}
}
