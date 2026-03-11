package docker

import "time"

type Container struct {
	Host       string
	HostAddr   string
	ID         string
	Name       string
	Image      string
	Command    string
	CreatedAt  string
	RunningFor string
	Ports      string
	Status     string
	State      string
	Labels     string
}

type HostSnapshot struct {
	Host        string
	Address     string
	Containers  []Container
	Err         error
	LastUpdated time.Time
}

type DeployRequest struct {
	Host        string
	ProjectName string
	ComposePath string
	EnvPath     string
}

type LogMessage struct {
	Line string
	Err  error
	Done bool
}
