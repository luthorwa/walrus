package docker

import "runtime"

// DockerStartHint возвращает подсказку, как запустить Docker на текущей ОС.
func DockerStartHint() string {
	return dockerStartHint(runtime.GOOS)
}

func dockerStartHint(goos string) string {
	switch goos {
	case "darwin":
		return "запустите Docker Desktop командой `open -a Docker`"
	case "linux":
		return "запустите Docker Engine командой `sudo systemctl start docker`"
	default:
		return "запустите Docker"
	}
}
