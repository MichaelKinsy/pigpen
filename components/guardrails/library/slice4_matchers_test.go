package guardrails

import "testing"

// Twins for the per-matcher titles of src/core/commands/dangerous.test.ts.
// Each table row in the upstream file is a literal `it(...)` title, so each one
// is a tw here rather than a loop row.

func assertMatch(t *testing.T, want string, words ...string) {
	t.Helper()
	if got := findMatch(words...); got != want {
		t.Fatalf("%v: got %q want %q", words, got, want)
	}
}

func TestDangerousRmTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches rm -rf", func(t *testing.T) {
		assertMatch(t, "recursive force delete", "rm", "-rf", "/tmp/test")
	})
	tw(t, "src/core/commands/dangerous", "matches rm -fr (reversed flags)", func(t *testing.T) {
		assertMatch(t, "recursive force delete", "rm", "-fr", "/tmp/test")
	})
	tw(t, "src/core/commands/dangerous", "matches rm -r -f (separate flags)", func(t *testing.T) {
		assertMatch(t, "recursive force delete", "rm", "-r", "-f", "/tmp/test")
	})
	tw(t, "src/core/commands/dangerous", "matches rm --recursive --force (long options)", func(t *testing.T) {
		assertMatch(t, "recursive force delete", "rm", "--recursive", "--force", "/tmp/test")
	})
	tw(t, "src/core/commands/dangerous", "matches rm --force --recursive (reversed long options)", func(t *testing.T) {
		assertMatch(t, "recursive force delete", "rm", "--force", "--recursive", "/tmp/test")
	})
	tw(t, "src/core/commands/dangerous", "matches rm -Rfv (grouped with extra flags)", func(t *testing.T) {
		assertMatch(t, "recursive force delete", "rm", "-Rfv", "/tmp/test")
	})
	tw(t, "src/core/commands/dangerous", "does not match rm -r (no force)", func(t *testing.T) {
		assertMatch(t, "", "rm", "-r", "/tmp/test")
	})
	tw(t, "src/core/commands/dangerous", "does not match rm -f (no recursive)", func(t *testing.T) {
		assertMatch(t, "", "rm", "-f", "/tmp/test")
	})
	tw(t, "src/core/commands/dangerous", "does not match echo rm -rf", func(t *testing.T) {
		assertMatch(t, "", "echo", "rm", "-rf", "/")
	})
}

func TestDangerousPrivilegeTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches sudo", func(t *testing.T) {
		assertMatch(t, "superuser command", "sudo", "apt", "update")
	})
	tw(t, "src/core/commands/dangerous", "matches sudo at start only", func(t *testing.T) {
		assertMatch(t, "", "echo", "sudo", "something")
	})
	tw(t, "src/core/commands/dangerous", "matches doas", func(t *testing.T) {
		assertMatch(t, "privileged command execution", "doas", "pkg_add", "vim")
	})
	tw(t, "src/core/commands/dangerous", "matches pkexec", func(t *testing.T) {
		assertMatch(t, "privileged command execution", "pkexec", "apt", "install", "firefox")
	})
}

func TestDangerousDdTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches dd with of= (output file)", func(t *testing.T) {
		assertMatch(t, "disk write operation", "dd", "if=/dev/zero", "of=/dev/sda")
	})
	tw(t, "src/core/commands/dangerous", "matches dd with of= in any order", func(t *testing.T) {
		assertMatch(t, "disk write operation", "dd", "of=/dev/sda", "if=/dev/zero")
	})
	tw(t, "src/core/commands/dangerous", "matches dd with progress and of=", func(t *testing.T) {
		assertMatch(t, "disk write operation", "dd", "status=progress", "of=/dev/sdb", "if=image.img")
	})
	tw(t, "src/core/commands/dangerous", "matches dd writing to /dev/null", func(t *testing.T) {
		assertMatch(t, "disk write operation", "dd", "if=/dev/sda", "of=/dev/null")
	})
	tw(t, "src/core/commands/dangerous", "does not match dd with only if= (read-only)", func(t *testing.T) {
		assertMatch(t, "", "dd", "if=/dev/sda")
	})
}

func TestDangerousMkfsTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches mkfs.ext4", func(t *testing.T) {
		assertMatch(t, "filesystem format", "mkfs.ext4", "/dev/sda1")
	})
	tw(t, "src/core/commands/dangerous", "matches mkfs.xfs", func(t *testing.T) {
		assertMatch(t, "filesystem format", "mkfs.xfs", "/dev/sdb1")
	})
	tw(t, "src/core/commands/dangerous", "matches plain mkfs", func(t *testing.T) {
		assertMatch(t, "filesystem format", "mkfs", "/dev/sda1")
	})
	tw(t, "src/core/commands/dangerous", "matches mkfs.vfat", func(t *testing.T) {
		assertMatch(t, "filesystem format", "mkfs.vfat", "/dev/sdc1")
	})
	tw(t, "src/core/commands/dangerous", "matches shred", func(t *testing.T) {
		assertMatch(t, "secure file overwrite", "shred", "-u", "secret.txt")
	})
	tw(t, "src/core/commands/dangerous", "matches wipefs", func(t *testing.T) {
		assertMatch(t, "filesystem signature wipe", "wipefs", "-a", "/dev/sda")
	})
	tw(t, "src/core/commands/dangerous", "matches blkdiscard", func(t *testing.T) {
		assertMatch(t, "block device discard", "blkdiscard", "/dev/nvme0n1")
	})
}

func TestDangerousPartitionTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches fdisk", func(t *testing.T) {
		assertMatch(t, "disk partitioning", "fdisk", "/dev/sda")
	})
	tw(t, "src/core/commands/dangerous", "matches sfdisk", func(t *testing.T) {
		assertMatch(t, "disk partitioning", "sfdisk", "/dev/sda")
	})
	tw(t, "src/core/commands/dangerous", "matches cfdisk", func(t *testing.T) {
		assertMatch(t, "disk partitioning", "cfdisk", "/dev/sda")
	})
	tw(t, "src/core/commands/dangerous", "matches parted", func(t *testing.T) {
		assertMatch(t, "disk partitioning", "parted", "/dev/sda")
	})
	tw(t, "src/core/commands/dangerous", "matches sgdisk", func(t *testing.T) {
		assertMatch(t, "disk partitioning", "sgdisk", "-l", "/dev/sda")
	})
}

func TestDangerousPermissionTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches chmod -R 777", func(t *testing.T) {
		assertMatch(t, "insecure recursive permissions", "chmod", "-R", "777", "/tmp")
	})
	tw(t, "src/core/commands/dangerous", "matches chmod --recursive 777", func(t *testing.T) {
		assertMatch(t, "insecure recursive permissions", "chmod", "--recursive", "777", "/tmp")
	})
	tw(t, "src/core/commands/dangerous", "matches chmod -R 0777", func(t *testing.T) {
		assertMatch(t, "insecure recursive permissions", "chmod", "-R", "0777", "/tmp")
	})
	tw(t, "src/core/commands/dangerous", "matches chmod -R a+rwx", func(t *testing.T) {
		assertMatch(t, "insecure recursive permissions", "chmod", "-R", "a+rwx", "/tmp")
	})
	tw(t, "src/core/commands/dangerous", "matches chmod -R ugo+rwx", func(t *testing.T) {
		assertMatch(t, "insecure recursive permissions", "chmod", "-R", "ugo+rwx", "/tmp")
	})
	tw(t, "src/core/commands/dangerous", "does not match chmod 755 (not world-writable)", func(t *testing.T) {
		assertMatch(t, "", "chmod", "755", "file")
	})
	tw(t, "src/core/commands/dangerous", "does not match chmod -R 755 (not world-writable)", func(t *testing.T) {
		assertMatch(t, "", "chmod", "-R", "755", "/tmp")
	})
	tw(t, "src/core/commands/dangerous", "matches chown -R", func(t *testing.T) {
		assertMatch(t, "recursive ownership change", "chown", "-R", "user:group", "/tmp")
	})
	tw(t, "src/core/commands/dangerous", "matches chown --recursive", func(t *testing.T) {
		assertMatch(t, "recursive ownership change", "chown", "--recursive", "user", "/tmp")
	})
	tw(t, "src/core/commands/dangerous", "does not match chown without -R", func(t *testing.T) {
		assertMatch(t, "", "chown", "user:group", "/tmp/file")
	})
}

func TestDangerousContainerTwins(t *testing.T) {
	tw(t, "src/core/commands/dangerous", "matches docker run --privileged", func(t *testing.T) {
		assertMatch(t, "container with privileged mode", "docker", "run", "--privileged", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "matches docker run --pid=host", func(t *testing.T) {
		assertMatch(t, "container with host PID namespace", "docker", "run", "--pid=host", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "matches docker run --network=host", func(t *testing.T) {
		assertMatch(t, "container with host network", "docker", "run", "--network=host", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "matches docker run --userns=host", func(t *testing.T) {
		assertMatch(t, "container with host user namespace", "docker", "run", "--userns=host", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "matches docker run --uts=host", func(t *testing.T) {
		assertMatch(t, "container with host UTS namespace", "docker", "run", "--uts=host", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "matches docker run --ipc=host", func(t *testing.T) {
		assertMatch(t, "container with host IPC", "docker", "run", "--ipc=host", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "matches docker run with root mount", func(t *testing.T) {
		assertMatch(t, "container with root filesystem mount", "docker", "run", "-v/:/host", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "matches docker run with docker socket", func(t *testing.T) {
		assertMatch(t, "container with docker socket access",
			"docker", "run", "-v", "/var/run/docker.sock:/var/run/docker.sock", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "does not match docker build", func(t *testing.T) {
		assertMatch(t, "", "docker", "build", "-t", "myimage", ".")
	})
	tw(t, "src/core/commands/dangerous", "does not match docker run without dangerous flags", func(t *testing.T) {
		assertMatch(t, "", "docker", "run", "alpine", "echo", "hello")
	})
	tw(t, "src/core/commands/dangerous", "matches podman run --privileged", func(t *testing.T) {
		assertMatch(t, "container with privileged mode", "podman", "run", "--privileged", "alpine")
	})
	tw(t, "src/core/commands/dangerous", "matches podman create --privileged", func(t *testing.T) {
		assertMatch(t, "container with privileged mode", "podman", "create", "--privileged", "alpine")
	})
}
