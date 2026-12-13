package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
)

// ContainerConfig holds configuration for creating a container
type ContainerConfig struct {
	Image      string
	Name       string
	Command    []string
	Env        []string
	Labels     map[string]string
	NetworkID  string
	Volumes    []string          // Mount points in format "host_path:container_path"
	Ports      map[string]string // Container port -> host port mapping
	AutoRemove bool
	Privileged bool
	OpenStdin  bool
}

// CreateContainer creates a new Docker container
func (c *Client) CreateContainer(ctx context.Context, config ContainerConfig) (string, error) {
	// Build port bindings
	portBindings := nat.PortMap{}
	exposedPorts := nat.PortSet{}
	for containerPort, hostPort := range config.Ports {
		// Parse port and protocol from containerPort (format: "port/protocol" or "port")
		// Parse host port and protocol from hostPort (format: "port/protocol" or "port")
		containerParts := strings.Split(containerPort, "/")
		hostParts := strings.Split(hostPort, "/")

		containerPortNum := containerParts[0]
		protocol := "tcp" // default
		if len(containerParts) > 1 {
			protocol = strings.ToLower(containerParts[1])
		}

		hostPortNum := hostParts[0]

		port, err := nat.NewPort(protocol, containerPortNum)
		if err != nil {
			return "", fmt.Errorf("invalid port %s/%s: %w", containerPortNum, protocol, err)
		}
		exposedPorts[port] = struct{}{}
		portBindings[port] = []nat.PortBinding{
			{
				HostIP:   "0.0.0.0",
				HostPort: hostPortNum,
			},
		}
	}

	// Build volume mounts
	mounts := make([]mount.Mount, 0, len(config.Volumes))
	for _, vol := range config.Volumes {
		parts := strings.SplitN(vol, ":", 2)
		if len(parts) != 2 {
			return "", fmt.Errorf("invalid volume format: %s (expected source:target)", vol)
		}
		
		source := parts[0]
		target := parts[1]
		
		// Determine mount type: named volumes don't start with / or .
		// Bind mounts have absolute paths (/) or relative paths (.)
		mountType := mount.TypeVolume
		if strings.HasPrefix(source, "/") || strings.HasPrefix(source, ".") {
			mountType = mount.TypeBind
		}
		
		mounts = append(mounts, mount.Mount{
			Type:   mountType,
			Source: source,
			Target: target,
		})
	}

	// Create container
	containerConfig := &container.Config{
		Image:        config.Image,
		Cmd:          config.Command,
		Env:          config.Env,
		Labels:       config.Labels,
		ExposedPorts: exposedPorts,
		OpenStdin:    config.OpenStdin,
		StdinOnce:    false, // stdin survives detach; needed for recovery re-attach
		Tty:          true,  // Always use TTY for simpler log handling and better compatibility
	}

	hostConfig := &container.HostConfig{
		PortBindings:  portBindings,
		Mounts:        mounts,
		AutoRemove:    config.AutoRemove,
		Privileged:    config.Privileged,
		RestartPolicy: container.RestartPolicy{Name: "no"},
	}

	var networkingConfig *network.NetworkingConfig
	if config.NetworkID != "" {
		// If NetworkID is provided, use it in networking config
		// NetworkMode will be set automatically by Docker
		networkingConfig = &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{
				config.NetworkID: {},
			},
		}
	}

	resp, err := c.cli.ContainerCreate(ctx, containerConfig, hostConfig, networkingConfig, nil, config.Name)
	if err != nil {
		return "", fmt.Errorf("failed to create container: %w", err)
	}

	return resp.ID, nil
}

// StartContainer starts a container
func (c *Client) StartContainer(ctx context.Context, containerID string) error {
	return c.cli.ContainerStart(ctx, containerID, container.StartOptions{})
}

// CopyToContainer extracts a tar archive into dstPath of a created or running
// container. Paths under a mounted volume are written into that volume.
func (c *Client) CopyToContainer(ctx context.Context, containerID, dstPath string, content io.Reader) error {
	return c.cli.CopyToContainer(ctx, containerID, dstPath, content, container.CopyToContainerOptions{})
}

// PullImage pulls a Docker image with progress logging
func (c *Client) PullImage(ctx context.Context, imageRef string) error {
	log.Printf("Pulling image %s...", imageRef)
	reader, err := c.cli.ImagePull(ctx, imageRef, image.PullOptions{})
	if err != nil {
		return fmt.Errorf("failed to pull image %s: %w", imageRef, err)
	}
	defer reader.Close()

	// Use a simple decoder to show progress every few seconds
	dec := json.NewDecoder(reader)
	lastLog := time.Now()
	for {
		var msg map[string]interface{}
		if err := dec.Decode(&msg); err != nil {
			if err == io.EOF {
				break
			}
			return err
		}

		if time.Since(lastLog) > 5*time.Second {
			if status, ok := msg["status"].(string); ok {
				progress := ""
				if p, ok := msg["progress"].(string); ok {
					progress = " " + p
				}
				log.Printf("[docker] %s: %s%s", imageRef, status, progress)
			}
			lastLog = time.Now()
		}
	}

	log.Printf("Successfully pulled image %s", imageRef)
	return nil
}

// StopContainer stops a container gracefully
func (c *Client) StopContainer(ctx context.Context, containerID string, timeout *time.Duration) error {
	var timeoutSecs *int
	if timeout != nil {
		secs := int(timeout.Seconds())
		timeoutSecs = &secs
	} else {
		defaultSecs := 30
		timeoutSecs = &defaultSecs
	}
	return c.cli.ContainerStop(ctx, containerID, container.StopOptions{Timeout: timeoutSecs})
}

// RemoveContainer removes a container
func (c *Client) RemoveContainer(ctx context.Context, containerID string, force bool) error {
	return c.cli.ContainerRemove(ctx, containerID, container.RemoveOptions{Force: force})
}

// GetContainerStatus returns the status of a container by ID or name
func (c *Client) GetContainerStatus(ctx context.Context, containerID string) (*ContainerStatus, error) {
	info, err := c.cli.ContainerInspect(ctx, containerID)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect container: %w", err)
	}

	status := &ContainerStatus{
		ContainerID: info.ID,
		ID:          info.ID,
		Name:        info.Name,
		Status:      info.State.Status,
		Running:     info.State.Running,
		ExitCode:    info.State.ExitCode,
		Labels:      info.Config.Labels,
	}

	if info.State.StartedAt != "" {
		startedAt, err := time.Parse(time.RFC3339Nano, info.State.StartedAt)
		if err == nil {
			status.StartedAt = &startedAt
		}
	}

	if info.State.FinishedAt != "" {
		finishedAt, err := time.Parse(time.RFC3339Nano, info.State.FinishedAt)
		if err == nil {
			status.FinishedAt = &finishedAt
		}
	}

	return status, nil
}

// GetContainerStatusByName returns the status of a container by name
// This is an alias for GetContainerStatus since Docker's inspect accepts both ID and name
func (c *Client) GetContainerStatusByName(ctx context.Context, containerName string) (*ContainerStatus, error) {
	return c.GetContainerStatus(ctx, containerName)
}

// ContainerStatus represents the status of a container
type ContainerStatus struct {
	ContainerID string            // Full container ID
	ID          string            // Alias for ContainerID (for backwards compatibility)
	Name        string            // Container name
	Status      string            // "created", "running", "exited", etc.
	Running     bool              // Whether container is currently running
	ExitCode    int               // Exit code if stopped
	StartedAt   *time.Time        // When container started
	FinishedAt  *time.Time        // When container finished
	Labels      map[string]string // Container labels
}

// ListContainers lists containers matching the given filters
func (c *Client) ListContainers(ctx context.Context, labelFilters map[string]string) ([]ContainerStatus, error) {
	// Convert filters to Docker format
	filterArgs := filters.NewArgs()
	for key, value := range labelFilters {
		filterArgs.Add("label", fmt.Sprintf("%s=%s", key, value))
	}

	containers, err := c.cli.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filterArgs,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list containers: %w", err)
	}

	statuses := make([]ContainerStatus, 0, len(containers))
	for _, cnt := range containers {
		name := ""
		if len(cnt.Names) > 0 {
			name = cnt.Names[0]
		}
		statuses = append(statuses, ContainerStatus{
			ID:      cnt.ID,
			Name:    name,
			Status:  cnt.Status,
			Running: cnt.State == "running",
		})
	}

	return statuses, nil
}

// CreateNetwork creates a Docker network
func (c *Client) CreateNetwork(ctx context.Context, name string, labels map[string]string) (string, error) {
	resp, err := c.cli.NetworkCreate(ctx, name, network.CreateOptions{
		Labels: labels,
	})
	if err != nil {
		return "", fmt.Errorf("failed to create network: %w", err)
	}
	return resp.ID, nil
}

// GetNetworkIDByName returns the ID of a network by its name
func (c *Client) GetNetworkIDByName(ctx context.Context, name string) (string, error) {
	networks, err := c.cli.NetworkList(ctx, network.ListOptions{
		Filters: filters.NewArgs(filters.Arg("name", name)),
	})
	if err != nil {
		return "", fmt.Errorf("failed to list networks: %w", err)
	}

	for _, n := range networks {
		if n.Name == name {
			return n.ID, nil
		}
	}

	return "", fmt.Errorf("network %s not found", name)
}

// RemoveNetwork removes a Docker network
func (c *Client) RemoveNetwork(ctx context.Context, networkID string) error {
	return c.cli.NetworkRemove(ctx, networkID)
}

// GetContainerLogs returns the logs from a container.
//
// since, if non-empty, is passed through to the Docker Engine API's `since`
// log filter (Unix timestamp or RFC3339) so only logs emitted at or after
// that point are returned — used to avoid replaying already-delivered logs
// when re-attaching to a container after a restart. Pass "" for no filter.
//
// timestamps, if true, has Docker prefix each returned log line with its
// RFC3339Nano timestamp (see docker.SplitLogTimestamp for parsing it back out).
func (c *Client) GetContainerLogs(ctx context.Context, containerID string, follow bool, tail string, since string, timestamps bool) (io.ReadCloser, error) {
	options := container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     follow,
		Tail:       tail,
		Since:      since,
		Timestamps: timestamps,
	}
	return c.cli.ContainerLogs(ctx, containerID, options)
}

// dockerLogTimestampLen is the width of the fixed-precision RFC3339Nano
// timestamp Docker prefixes to each log line when Timestamps: true is set,
// e.g. "2024-01-15T10:30:00.123456789Z".
const dockerLogTimestampLen = len("2006-01-02T15:04:05.000000000Z")

// SplitLogTimestamp splits a log line that was read with timestamps=true
// (see GetContainerLogs) into its emission time and the remaining message.
// ok is false if line doesn't start with a recognizable Docker log timestamp,
// in which case rest is returned unchanged.
func SplitLogTimestamp(line string) (ts time.Time, rest string, ok bool) {
	if len(line) < dockerLogTimestampLen+1 || line[dockerLogTimestampLen] != ' ' {
		return time.Time{}, line, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, line[:dockerLogTimestampLen])
	if err != nil {
		return time.Time{}, line, false
	}
	return parsed, line[dockerLogTimestampLen+1:], true
}

// AttachToContainer attaches to a running container for stdin input only.
// Stdout/Stderr are not attached here because container output is read
// independently via GetContainerLogs; attaching them with no reader would
// cause backpressure that could stall the container process.
func (c *Client) AttachToContainer(ctx context.Context, containerID string) (types.HijackedResponse, error) {
	options := container.AttachOptions{
		Stream: true,
		Stdin:  true,
		Stdout: false,
		Stderr: false,
	}
	return c.cli.ContainerAttach(ctx, containerID, options)
}
