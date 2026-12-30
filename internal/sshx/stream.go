package sshx

import (
	"context"
	"errors"
	"io"
	"time"

	"golang.org/x/crypto/ssh"
)

// StreamOut runs command over SSH and streams its stdout directly into dst without
// buffering the full payload in memory. Stderr stays capped at MaxOutput.
// A non-zero exit code is returned in Result.ExitCode with err == nil.
func StreamOut(ctx context.Context, c *ssh.Client, command, stdin string, dst io.Writer) (*Result, error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	var errOut limitedBuffer
	sess.Stdout = dst
	sess.Stderr = &errOut
	if stdin != "" {
		w, err := sess.StdinPipe()
		if err != nil {
			return nil, err
		}
		go func() {
			_, _ = w.Write([]byte(stdin))
			_ = w.Close()
		}()
	}

	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- sess.Run(command) }()
	var runErr error
	select {
	case runErr = <-done:
	case <-ctx.Done():
		_ = sess.Close()
		return nil, ctx.Err()
	}

	res := &Result{Stderr: errOut.String(), Truncated: errOut.truncated, Duration: time.Since(start)}
	var exit *ssh.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exit):
		res.ExitCode = exit.ExitStatus()
	default:
		return nil, runErr
	}
	return res, nil
}

// StreamIn runs command over SSH and streams src into its stdin while capturing stdout/stderr
// capped at MaxOutput. Used to feed backup archives into ephemeral restore containers.
func StreamIn(ctx context.Context, c *ssh.Client, command string, src io.Reader) (*Result, error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	var out, errOut limitedBuffer
	sess.Stdout, sess.Stderr = &out, &errOut
	sess.Stdin = src

	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- sess.Run(command) }()
	var runErr error
	select {
	case runErr = <-done:
	case <-ctx.Done():
		_ = sess.Close()
		return nil, ctx.Err()
	}

	res := &Result{Stdout: out.String(), Stderr: errOut.String(), Truncated: out.truncated || errOut.truncated, Duration: time.Since(start)}
	var exit *ssh.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exit):
		res.ExitCode = exit.ExitStatus()
	default:
		return nil, runErr
	}
	return res, nil
}
