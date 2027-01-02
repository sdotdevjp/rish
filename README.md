# rish

A Linux user-mode sandbox for RISC-V, built from scratch.

`rish` runs RV64GC Linux programs by emulating the CPU in software and
translating Linux system calls, built for the modern RISC-V specification
and aimed at three hosts: **iOS, Android, and Web (WebAssembly)**.

The core is written in Go: a single platform-independent module that
cross-compiles with one toolchain — native for development, `GOOS=js
GOARCH=wasm` for Web, and through gomobile for iOS and Android later.
Platform front-ends come after the core can run a shell.

## Status

Day 32. What works:

- RV64I interpreter: OP / OP-IMM / loads / stores / branches / JAL / JALR /
  LUI / AUIPC / `ecall` / `ebreak`, plus the RV64 W-forms (OP-IMM-32 /
  OP-32), the RV64M multiply/divide extension, the RV64A atomic
  extension (LR/SC and the AMO read-modify-write instructions), and RVC
  compressed instructions
- The full RV64F/RV64D floating-point extensions: loads and stores
  (FLW / FLD / FSW / FSD and the compressed C.FLD / C.FSD / C.FLDSP /
  C.FSDSP), arithmetic (FADD / FSUB / FMUL / FDIV / FSQRT and the
  fused FMADD / FMSUB / FNMSUB / FNMADD), FSGNJ sign injection,
  FMIN / FMAX, comparisons (FEQ / FLT / FLE), FCLASS, FMV between the
  integer and FP register files, and FCVT in every direction (S ↔ D,
  and to / from W / WU / L / LU) with the instruction's rounding mode
  honoured by arithmetic and conversions alike. Single-precision
  results are NaN-boxed, an improperly boxed single-precision
  operand reads as the canonical NaN, and NaN results are the
  canonical NaN, as the spec requires. The `fflags` / `frm` /
  `fcsr` CSRs are live: `frm` steers every operation that uses the
  dynamic rounding mode (a reserved mode — 5, 6, or a `frm` of 7
  under DYN — is an illegal instruction), and execution accrues
  the exception flags in `fflags`. The exact result of an
  operation is formed as a rational number and rounded once to
  the destination format, so the directed modes and
  nearest-away are exact rather than adjustments of a
  nearest-even result, inexactness is known exactly, and a fused
  multiply-add rounds its exact product-plus-addend once.
  Overflow, underflow, divide-by-zero and invalid follow
  IEEE 754: an sNaN operand, `0/0`, `Inf - Inf`, `0 * Inf` and
  `sqrt` of a negative raise NV, a finite nonzero divided by
  zero raises DZ, FEQ signals NV only for an sNaN while FLT/FLE
  signal it for any NaN, and an out-of-range or NaN float-to-int
  conversion raises NV (an inexact one, NX) and saturates
- Flat guest memory with checked load/store at every width
- ELF64 loader for little-endian RISC-V, including `PT_INTERP`: the
  interpreter is loaded at its own bias and started first, with the
  auxv describing the main executable and `AT_BASE` pointing at the
  interpreter, as the kernel does
- A Linux initial stack (argc / argv / envp / auxv with AT_PHDR,
  AT_PAGESZ, AT_RANDOM, …) and the program break set from the image
- Linux syscall layer (RISC-V ABI): `write`, `writev`, `read`, `readv`,
  `pread64`, `pwrite64`, `ioctl` (ENOTTY), `exit`, `exit_group`, `brk`,
  `set_tid_address`, `set_robust_list`, `uname`, `prlimit64`, `mmap`,
  `munmap`, `msync`, `mprotect`, `dup`, `dup3`,
  `getdents64`, `pipe2`, `fcntl`, `getcwd`, `chdir`, `fchdir`,
  `statfs`, `fstatfs`, `getrandom`, `sched_getaffinity`,
  `sched_setaffinity`, `getpid` and the other id
  syscalls; anything else returns `-ENOSYS`
- File-backed `mmap`: anonymous mappings come from a bump arena, as
  before, and a mapping of a regular host file is populated from the
  file at `mmap` time — the bytes from the offset, with the tail of
  the last page past EOF reading as zero, as the kernel presents it.
  The kernel's error rules are followed: a zero length or an
  unaligned offset is `EINVAL`, a bad descriptor `EBADF`, a pipe,
  socket or directory `ENODEV`, and a shared writable mapping on a
  read-only descriptor (or a readable mapping on a write-only one)
  `EACCES`. `MAP_FIXED` places the mapping at the guest's address,
  replacing what it covers. Two simplifications come from the flat
  memory: pages wholly past EOF read as zero instead of raising
  `SIGBUS` (rish has no fault machinery), and a `MAP_SHARED`
  mapping's writes reach the host file at `msync` or `munmap`, not
  the moment they are made — clamped to the file's size, since the
  kernel never extends a file from a mapping. A mapping keeps its
  file description alive past `close`, as on Linux, and `execve`
  drops the old image's mappings. `munmap` reclaims the arena: the
  freed range goes on a free list that later mappings reuse (first
  fit) before the bump cursor advances, with adjacent free ranges
  coalesced. Only the part of a freed range that no surviving
  mapping record overlaps becomes reusable — a partially unmapped
  file mapping keeps its record, and its bytes must not be handed
  to a new mapping whose writes the record's later write-back
  would copy into the file. `pread64` / `pwrite64` do positioned I/O on host files and
  answer `ESPIPE` for anything else
- Process identity: `getppid`, `getpgid`, `getsid`, `setsid`,
  `setpgid`, `getgroups` and `umask`, on the corrected asm-generic
  numbering (173 is `getppid`, not `geteuid`; `getegid` is 177 and
  no longer falls through to `-ENOSYS`). The initial process is
  pid 1 with parent 0, leader of its own process group and session;
  a forked child inherits the group and session, records its
  parent, and can `setsid` (a group leader gets `EPERM`, as on
  Linux). There are no supplementary groups. `umask` (starting
  at 022) is applied to file creation as the kernel applies it —
  `mode & ~umask` over the permission bits for `openat` with
  `O_CREAT`, `mkdirat`, `mknodat` and a unix socket's `bind` —
  and the guest's mask decides alone: a file the guest creates
  gets exactly those bits even though the host process has a
  mask of its own, which the creation paths set aside with a
  chmod on the new entry (an existing file opened with `O_CREAT`
  keeps its mode, as on Linux)
- CPU affinity: `sched_getaffinity` and `sched_setaffinity`. The
  guest has exactly one CPU — one process runs on one emulated
  processor — so the mask can only ever hold CPU 0, and the calls
  follow the kernel's rules around its one-word cpumask: pid 0 (or
  the caller's own pid) names the caller and anything else is
  `ESRCH`, a `getaffinity` buffer smaller than the cpumask is
  `EINVAL`, a successful `getaffinity` writes exactly the cpumask's
  8 bytes and returns 8 (the raw return libc turns into 0), and a
  `setaffinity` mask with no usable CPU in it — empty, or naming
  only CPUs the guest does not have — is `EINVAL`. A forked child
  inherits the mask. Before this, both calls returned `-ENOSYS`
  and BusyBox `nproc` failed outright
- Name and metadata syscalls: `mknodat`, `mkdirat`, `symlinkat`, `linkat`,
  `renameat`, `renameat2` (plain renames and `RENAME_NOREPLACE`;
  `RENAME_EXCHANGE` / `RENAME_WHITEOUT` are refused), `readlinkat`,
  `faccessat`, `fchmod`, `fchmodat`, `fchmodat2`, `fchown`,
  `fchownat`, `truncate`, `ftruncate` and `utimensat` (explicit
  times, `UTIME_NOW` / `UTIME_OMIT`, and a symlink's own times with
  `AT_SYMLINK_NOFOLLOW`). `fchmodat` takes no flags argument in
  the kernel ABI — it always follows a final symlink, and musl
  leaves the fourth register unset — so the flags form is
  `fchmodat2`, as on Linux. Symlink targets are stored and read
  back verbatim: they are guest paths, never host paths.
  `mknodat` creates regular files, FIFOs and socket nodes;
  character and block devices are `EPERM`, as they are for any
  unprivileged caller — the guest is uid 1000 with no
  `CAP_MKNOD`, and the host process's privilege is not the
  guest's to spend
- `ppoll` (syscall 73 — RISC-V Linux has no legacy `poll`; musl's
  `poll()` is built on `ppoll`): readiness for the stdin buffer
  (readable, at EOF as well), the captured output (writable), host
  files (always ready, as on Linux) and pipes (`POLLIN` with data,
  `POLLHUP` once the writers are gone, `POLLERR` on a write end
  with no readers, `POLLNVAL` for a descriptor that is not open).
  It never blocks: execution is sequential, so a descriptor that is
  not ready now cannot become ready by waiting, and `ppoll` returns
  0 at once as if the timeout had expired
- Time: `clock_gettime`, `clock_getres`, `gettimeofday` and the
  sleeps (`nanosleep`, `clock_nanosleep`), all from the host's
  clocks — `CLOCK_REALTIME` is the wall clock, the monotonic
  family counts from the host process start, the CPU-time clocks
  report elapsed time, and `clock_getres` reports 1ns (1ms for
  the COARSE clocks). The sleeps really sleep: no other process
  needs to run for time to pass. Both `clock_gettime` and its
  musl fallback `gettimeofday` are implemented, because musl's
  fallback ignores the second call's return value — with both
  missing, BusyBox `date` printed a garbage 1970 date built from
  uninitialised stack instead of failing
- Signals: `kill`, `tkill`, `tgkill`, `rt_sigaction`,
  `rt_sigprocmask`, `rt_sigpending` and `rt_sigreturn`. Delivery is
  synchronous — the process only ever signals itself — and follows
  the kernel's `rt_sigframe`: the interrupted registers, FP state
  and signal mask are saved on the guest stack, the handler runs
  with `a0`/`a1`/`a2` set to the signal, a `siginfo_t` and a
  `ucontext_t`, and `ra` points at a two-instruction `rt_sigreturn`
  trampoline at the end of the frame (rish has no VDSO). Blocked
  signals pend and are delivered on unblock; default dispositions
  follow the kernel (SIGCHLD/SIGURG/SIGWINCH ignored, the stop
  signals treated as ignored since a stopped process could never
  be continued here, the rest terminating), a signal death is
  reported to a parent's `wait4` as the killing signal, and
  SIGKILL/SIGSTOP can be neither caught, blocked nor ignored
- A virtual terminal, opt-in only (`Machine.Terminal`, the CLI's
  `--tty`): fds 0, 1 and 2 become one terminal device sharing a
  termios and a window size, and the `ioctl` requests `TCGETS`,
  `TCSETS`, `TCSETSW`, `TCSETSF`, `TIOCGWINSZ` and `TIOCSWINSZ`
  succeed on them, with the kernel's standard termios
  (`tty_std_termios`) and an 80x24 window as the defaults.
  `TCSETSF` also discards unread stdin, the flush it names. It is
  off by default on purpose: the stdin buffer and the captured
  output are not a terminal, every terminal ioctl on them returns
  `ENOTTY`, and musl's `isatty` — a `TIOCGWINSZ` probe — correctly
  answers 0; claiming otherwise would flip buffer-fed programs
  into interactive behaviour the buffer cannot serve. Host files
  and pipes are never a tty either
- A line discipline behind that terminal: input translation
  (`IGNCR` / `ICRNL` / `INLCR`), canonical-mode editing — a read
  never crosses a line boundary, `VERASE` / `VKILL` / `VWERASE`
  edit the line being cooked, and `VEOF` delivers what precedes
  it (a `VEOF` on an empty line is one zero-length read) — echo
  (`ECHO` / `ECHOE` / `ECHOK` / `ECHOKE` / `ECHOCTL` / `ECHONL`,
  with the visual erase for editing keys), and output
  post-processing (`OPOST` with `ONLCR` turning NL into CR NL
  and `OCRNL` turning CR into NL; the guest is still told its
  own byte count), driven by a tracked output column: `ONOCR`
  drops a CR at column 0 (the CR that `ONLCR` inserts is
  subject to it too), and `ONLRET` makes NL reset the column
  as CR does — a bare NL without it leaves the column alone.
  A tab advances the column to the next multiple of eight and
  a backspace steps it back one. The end of the stdin buffer
  ends a canonical line, since the buffer is all the input
  there will ever be.
  Signal characters (`ISIG`): `VINTR` / `VQUIT` / `VSUSP` raise
  `SIGINT` / `SIGQUIT` / `SIGTSTP` through the ordinary signal
  machinery with `SI_KERNEL`, in canonical and raw mode alike.
  The character is echoed in caret form and never reaches the
  line; unless `NOFLSH` is set, the input accumulated before it
  is flushed — the line being cooked and any cooked-but-unread
  bytes are dropped, and so is output held by flow control —
  while input after the character is untouched, since the
  kernel processes characters in order (measured on a host
  terminal: `ab^Ccd` reads back as `cd`). A caught signal
  interrupts the read: the handler runs first and the
  interrupted context resumes with `-EINTR`, or, under
  `SA_RESTART`, with the read itself re-executed from the
  post-flush input; a blocked signal pends and an ignored one
  is dropped, and the read goes on either way. Flow control
  (`IXON`): `VSTOP` holds guest output and echo in a queue —
  writes still report their full count, where a real terminal
  would block the writer, which a sequential model cannot do
  without deadlocking on the `VSTART` that would never be
  read — and `VSTART` releases the queue in order. What the
  discipline still does not do: there is no job control, and
  `VREPRINT` is not applied (`VDISCARD` is not supported
  under Linux at all)
- Sockets, host-backed: `socket`, `socketpair`, `bind`, `listen`,
  `accept`, `accept4`, `connect`, `getsockname`, `getpeername`,
  `sendto`, `recvfrom`, `sendmsg`, `recvmsg` (no control data),
  `setsockopt`, `getsockopt` and `shutdown` over real host sockets
  (`AF_INET`, `AF_INET6`, `AF_UNIX`), so the host kernel provides
  the protocol semantics — including completing a TCP handshake
  into a listener's backlog before `accept`, which is what lets a
  single guest process run both ends of a loopback connection
  while rish executes one process at a time. `read` / `write` /
  `readv` / `writev` work on sockets, `fstat` reports `S_IFSOCK`,
  `ppoll` readiness comes from the host kernel, and a unix socket
  path inside a guest root resolves inside the root. Blocking is
  the host's: a receive with nothing behind it waits on the host
  socket, as a guest thread would. Darwin hosts (macOS and iOS)
  run the same layer through a translation of the guest's ABI
  numbers — address families (`AF_INET6` is 30 there, not 10),
  `SOL_SOCKET` option numbers, `MSG_*` flags and errno numbers —
  plus `accept` in place of `accept4` and a 32-bit-word `FdSet`
  for readiness; the one refusal there is an abstract unix
  socket, which Darwin does not have and which returns
  `EOPNOTSUPP`. That path is verified by cross-compiling for
  `darwin/arm64` and `ios/arm64`; it has not run on a device yet
- Processes: `clone`, `execve` and `wait4`. There is only ever one
  running process: a forked child runs to completion inside the
  `clone` syscall, on a copy of the parent's memory and a descriptor
  table that shares the parent's open file descriptions, and leaves
  a zombie status for the parent's `wait4`. Pipes are in-memory
  buffers, so a pipeline's producer finishes (and closes its end)
  before the consumer starts. `execve` loads a fresh image with the
  caller's argv and envp; a path that does not resolve to a RISC-V
  executable on the host falls back to the program the machine was
  started with, which is how a shell re-executes its own multi-call
  binary for applets
- A host-backed filesystem: `openat`, `close`, `lseek`, `fstat`,
  `newfstatat`, `unlinkat` and `getdents64` over real host files,
  with a guest
  descriptor table whose entries are open file descriptions, as on
  Linux: fd 0 starts as a caller-supplied stdin buffer and fds 1 and
  2 as the captured output, fds from 3 up are host files, and `dup3`
  can replace any of them (BusyBox gzip puts its input file on
  stdin that way). Guest paths are passed through to the host for
  now, like the interpreter lookup
- Real `stat` identity: `fstat` / `newfstatat` report the host
  file's own `st_dev`, `st_ino` and `st_rdev`, its hard-link count
  in `st_nlink`, its block size and block count, and its real
  `st_atime` / `st_ctime` — before, every file claimed inode 1,
  one link and the mtime for all three times. Two names for one
  file now agree with each other and with the `d_ino` that
  `getdents64` reports, and a device file carries its device
  number. The synthetic standard-stream, pipe and socket infos
  have no host file behind them and keep the old defaults;
  `st_uid` / `st_gid` stay the guest's 1000
- Filesystem statistics: `statfs` / `fstatfs` report the host
  filesystem behind a guest path or descriptor in the 120-byte
  asm-generic `struct statfs` — the block and inode counts
  BusyBox `df` prints, which before failed with `-ENOSYS` on
  every mount point it probed. The synthetic descriptions still
  answer, with their own filesystem magic and zero counts, as
  the kernel does for a pipe or a socket; on the Web build the
  calls return `-ENOSYS`, since there is no host filesystem to
  ask
- A guest rootfs (`--root DIR`): the directory becomes the guest's
  `/`. Every guest path — `openat`, `newfstatat`, `unlinkat`,
  `chdir`, `execve` and the `PT_INTERP` lookup — goes through one
  resolver that walks the path inside the root following symlinks
  as the kernel does (an absolute target restarts at the guest
  root, `..` at the guest root stays there), so no guest path can
  name a host file outside the root. The guest working directory
  is tracked as a guest path, separate from the host's. Without
  `--root`, guest paths pass through to the host as before
- A built-in guest program that prints `Hello, world!` through a raw
  `write` ecall, with no libc involved
- A Web front-end (`cmd/rish-wasm`, page in `web/`): the whole
  sandbox cross-compiles to `GOOS=js GOARCH=wasm`. In the browser it
  runs the built-in hello world and statically linked ELF programs
  supplied as bytes, with the guest's stdin as a caller string and
  its output captured. Host-dependent parts degrade honestly there:
  socket syscalls return `-ENOSYS`, socket readiness is always
  none, an `openat` asking for `O_NOFOLLOW` is refused rather than
  silently following the link, and dynamically linked programs are
  refused with a message — a browser tab has no filesystem to look
  the interpreter up in
- A mobile front-end binding (`mobile/`, for `gomobile bind`):
  the run logic behind the Web front-end now lives once in
  `internal/runner` — the built-in hello world and statically
  linked ELF programs supplied as bytes, stdin as a string, output
  captured — and `mobile` exposes it with the restricted types
  `gomobile bind` accepts (`Result` struct, byte slices, strings),
  ready to bind into an Android AAR or an iOS XCFramework. The
  package cross-compiles for both targets with the plain Go
  toolchain, which is how it is verified here; the native apps
  around the binding are still to come. Android and iOS guests
  both get the full host-backed machine including sockets:
  Android shares the guest's Linux ABI, and iOS goes through the
  Darwin translation described above

```console
$ go run ./cmd/rish
Hello, world!
$ go test ./...
```

With a static RISC-V ELF as an argument, `rish` loads and runs it
instead. A statically linked musl hello world (built with a riscv64 musl
cross toolchain) runs end to end, including `printf` formatting and
`malloc`:

```console
$ go run ./cmd/rish hello-musl
Hello, musl!
```

A dynamically linked musl hello world runs too. Without a guest
root, the interpreter named by `PT_INTERP` is looked up on the
host: at the exact path, or next to the program under its base name
(e.g. `./ld-musl-riscv64.so.1`). With `--root`, it is looked up
inside the root instead.

```console
$ go run ./cmd/rish hello-dyn
Hello, musl!
```

A musl program that opens and reads a file works too — this `cat`
prints a host file through `openat` / `readv` / `writev`:

```console
$ go run ./cmd/rish cat-musl /etc/hostname
…
```

A real BusyBox binary (statically linked, from Alpine's riscv64
`busybox-static` package) runs too: its `cat`, `wc` and `ls` applets
work on files, and `wc` works on piped stdin, which the CLI now feeds to
the guest's fd 0 when stdin is not a terminal:

```console
$ go run ./cmd/rish busybox wc wctest.txt
        2         5        24 wctest.txt
$ printf 'a b c\nd e\n' | go run ./cmd/rish busybox wc
        2         5        10
```

BusyBox `gzip` works too — compressing and decompressing, to
stdout, from stdin, and in place (the `.gz` is written and the
original removed):

```console
$ go run ./cmd/rish busybox gzip -c file.txt | gzip -dc
…
$ go run ./cmd/rish busybox gzip -dc file.txt.gz
…
```

BusyBox `ls` works too, in the current directory or on a path,
including `-l` listings (directory entries come from `getdents64`,
which snapshots the host directory and serves entries by index —
the same index space its `d_off` cookies and directory `lseek`
use):

```console
$ go run ./cmd/rish busybox ls
a.txt
b.log
subdir
$ go run ./cmd/rish busybox ls /nonexistent
ls: /nonexistent: No such file or directory
```

The BusyBox shell works too — scripts and `sh -c`, external
commands, pipelines, redirections, command substitution, functions
and exit statuses:
```console
$ go run ./cmd/rish busybox sh -c 'cat file.txt | wc -l'
        1
$ printf 'x=$(cat file.txt)\necho "got: $x"\nexit 3\n' | go run ./cmd/rish busybox sh
got: …
$ echo $?
3
```

File management works too — the name and metadata syscalls behind
`mkdir`, `ln`, `mv`, `chmod`, `touch`, `readlink` and `truncate`,
inside the shell, in a plain directory or a guest root alike:

```console
$ go run ./cmd/rish busybox sh -c 'mkdir d; echo hi > d/f; ln -s d/f l; mv d/f d/g; chmod 600 d/g; readlink l; touch -d @1000000000 d/g; stat -c %Y d/g'
d/f
1000000000
```

Node creation works too — `mknodat` behind BusyBox `mkfifo` and
`mknod`, with device nodes refused as they are for any
unprivileged caller:

```console
$ go run ./cmd/rish busybox sh -c 'mknod p p; ls -l p; mknod null c 1 3'
prw-rw----    1 1000     1000             0 Dec 21 16:25 p
mknod: null: Operation not permitted
```

Process identity works too — a musl program asking who it is,
and the shell's `umask` builtin round-tripping through the
`umask` syscall:

```console
$ go run ./cmd/rish ids-musl
pid=1 ppid=0 uid=1000 euid=1000 gid=1000 egid=1000
pgid=1 sid=1 groups=0
umask old=022 newcheck=077
setsid=-1 errno=Operation not permitted
$ go run ./cmd/rish busybox sh -c 'umask; umask 077; umask'
0022
0077
```

The mask shapes what the guest creates, too — files, directories
and FIFOs alike, and with the mask cleared the full creation mode
survives even under a host process whose own mask would cut it:

```console
$ go run ./cmd/rish busybox sh -c 'umask 077; echo hi > a.txt; mkdir d; mkfifo p; stat -c "%a %n" a.txt d p'
600 a.txt
700 d
600 p
$ go run ./cmd/rish busybox sh -c 'umask 000; echo hi > a.txt; stat -c %a a.txt'
666
```

File-backed `mmap` works too — a musl program mapping a file
privately, then through a shared mapping whose writes land in the
file at `msync` and again at `munmap`, after the descriptor is
already closed:

```console
$ go run ./cmd/rish mmap-musl
private: hello mmap world tail=0 0
after msync: HELLO mmap world
after munmap: byeLO mmap world
size=16
```

Unmapped memory is reusable, too — a musl program that maps and
unmaps a 1 MiB anonymous range 64 times in a row (64 MiB in total,
in an 8 MiB arena) gets the same address back every time:

```console
$ go run ./cmd/rish munmap-musl
munmap loop ok: 64 x 1MiB, addr reused=1
```

Stat identity works too — a musl program stating a hard-linked
pair and a device file reports exactly what the host reports:

```console
$ go run ./cmd/rish stat-musl /tmp/rishstat/a.txt /tmp/rishstat/b.txt /dev/null
/tmp/rishstat/a.txt dev=90 ino=29 nlink=2 rdev=0 atime=…
/tmp/rishstat/b.txt dev=90 ino=29 nlink=2 rdev=0 atime=…
/dev/null dev=86 ino=4 nlink=1 rdev=259 atime=…
```

Filesystem statistics work too — BusyBox `df` agrees with the
host's own numbers for the same mount point:

```console
$ go run ./cmd/rish busybox df /tmp
Filesystem           1K-blocks      Used Available Use% Mounted on
tmpfs                   524288      9364    514924   2% /tmp
$ go run ./cmd/rish statfs-musl
statfs /tmp: type=1021994 bsize=4096 blocks>0=1 bavail>0=1 files>0=1 namelen=255 frsize=4096
fstatfs agrees: type=1 blocks=1
missing: r=-1 errno=2
badfd: r=-1 errno=9
```

Entropy works too — `getrandom` is served in full from the host's
cryptographic random source, with the kernel's flag validation
(an unknown flag bit, or `GRND_RANDOM` together with
`GRND_INSECURE`, is `EINVAL`, and a zero length succeeds without
touching memory). The flag distinctions are otherwise
unobservable here: the host's entropy is always ready, so
`GRND_NONBLOCK` never has an `EAGAIN` to report:

```console
$ go run ./cmd/rish gr-musl
n=16 first=…
n2=16 differ=1
badflags=-1 errno=22
len0=0 errno=0
insecure=4 errno=0
random+insecure=-1 errno=22
```

CPU affinity works too — a musl program asking for its mask, and
BusyBox `nproc`, which asks `sched_getaffinity` before anything
else and used to fail with `-ENOSYS`:

```console
$ go run ./cmd/rish aff-musl
get ret=8 count=1 cpu0=1
badpid ret=-1 errno=3
short ret=-1 errno=22
setempty ret=-1 errno=22
setcpu0 ret=0 errno=0
nproc=1
$ go run ./cmd/rish busybox nproc
1
```

Setting `RISH_TRACE=1` logs every guest syscall to stderr.

An Alpine rootfs works too. With the riscv64 `alpine-minirootfs`
tarball extracted to a directory, `--root` runs its dynamically
linked BusyBox and its shell entirely inside the root — applets
resolve through the root's symlinks (`/bin/sh` → `/bin/busybox`,
`/etc/os-release` → `../usr/lib/os-release`), the interpreter is
the root's own `/lib/ld-musl-riscv64.so.1`, and files the guest
creates land inside the root:

```console
$ go run ./cmd/rish --root alpine /bin/sh -c 'cat /etc/os-release; pwd'
NAME="Alpine Linux"
…
$ go run ./cmd/rish --root alpine /bin/sh -c 'cat /etc/passwd | wc -l'
17
```

Floating point works too: a musl program doing `double` and `float`
arithmetic and printing with `%f` runs, and so does BusyBox `awk`:

```console
$ go run ./cmd/rish fp-musl
d: 4.75 2.25 4.38 2.80
f: 1.25 5.00
$ go run ./cmd/rish busybox awk 'BEGIN{print 3.5+1.25, 10/3, sqrt(2.25)}'
4.75 3.33333 1.5
```

The floating-point environment works too — a musl program driving
`fenv` sees the flags each operation raises, and `fesetround`
steers arithmetic through the dynamic rounding mode (shown as
result bits, since `%g` formatting does FP arithmetic of its own
that the mode would disturb):

```console
$ go run ./cmd/rish fenv-musl
1/0=inf
div0: div0=1 inv=0 ovf=0 und=0 inx=0
0/0 isnan=1
invalid: div0=0 inv=1 ovf=0 und=0 inx=0
1/3=0.33333333333333331
inexact: div0=0 inv=0 ovf=0 und=0 inx=1
ovf isinf=1
overflow: div0=0 inv=0 ovf=1 und=0 inx=1
und=0
underflow: div0=0 inv=0 ovf=0 und=1 inx=1
up bits: 3ff0000000000001
down bits: bff0000000000001
near bits: 3ff0000000000000
```

`poll` works too, through `ppoll` — a musl program polling stdin,
stdout, a bad descriptor and both ends of a pipe:

```console
$ go run ./cmd/rish poll-musl
n=3 in=1 out=1 bad=1
empty=0
filled=1 rev=1
hup=1 in=1
inf=1
```

Time works too — BusyBox `date` agrees with the host clock, and
`sleep` takes the time it asks for:

```console
$ go run ./cmd/rish busybox date -u +%s
1797686871
$ go run ./cmd/rish busybox sleep 1   # takes one second
```

A terminal appears only when the caller asks for one — the same
musl program under `--tty`, and without it:

```console
$ go run ./cmd/rish --tty tty-musl
isatty in=1 out=1 err=1
tcgetattr=ok canon=1 echo=1 isig=1 icrnl=1 opost=1
winsz row=24 col=80
$ go run ./cmd/rish tty-musl
isatty in=0 out=0 err=0
tcgetattr=err
```

The line discipline works too — a musl program reading with raw
`read` calls under `--tty`, fed input that contains a DEL, a
`^D` on an empty line, and (after it switches to raw mode) a
`^D` as data. The first line shows the echo with its visual
erase, every guest newline reaches the capture as CR NL, the
`^D` on an empty line is the zero-length second read, and the
raw read returns the `^D` and DEL as ordinary bytes (␈ in this
transcript stands for one backspace byte, and each line ending
shown is a CR NL pair):

```console
$ printf 'ab\177X\n\004hi\nw\004\177\n' | go run ./cmd/rish --tty ldterm-musl
ab␈ ␈X
[r1 n=3:aX
]
[r2 n=0:]
hi
[r3 n=3:hi
]
[raw n=4:w^D^?
]
done
```

Signal characters work too — a musl program with a `SIGINT`
handler installed without `SA_RESTART`, a `SIGQUIT` handler
with it, and the default `SIGTSTP`, fed a `^C` in its first
read, a `^Z` in its second and a `^\` in its third. The `^C`
flushes `ab` and the read fails with `EINTR` once the handler
has run, the `^Z` flushes `cd` and is ignored, and the `^\`
handler runs while its read restarts and returns what follows
(each line ending shown is a CR NL pair):

```console
$ printf 'ab\003cd\032ef\nx\034y\n' | go run ./cmd/rish --tty ttysig-musl
ab^CINT
[r1 err errno=4]
cd^Zef
[r2 n=3:ef
]
x^\QUIT
y
[r3 n=2:y
]
[r4 n=0:]
done
```

Flow control works too — a musl program (echo off, so the
transcript stays readable) whose first read is opened by a
`^S`: its report of that read is held until the `^Q` opening
the second read releases it, ahead of the second report:

```console
$ printf '\023one\n\021two\n' | go run ./cmd/rish --tty ttyixon-musl
start
[r1 n=4:one
]
[r2 n=4:two
]
end
```

Column-aware output processing works too — a musl program
that sets `OPOST | ONOCR` and writes a leading CR, a doubled
CR and a CR after a bare NL, then adds `ONLRET` and writes a
CR after another NL. The leading and doubled CRs are dropped
at column 0, the CR after the first NL survives (the column
is still 1 without `ONLRET`), and the CR after the second NL
is dropped once `ONLRET` makes NL reset the column (shown
here with each CR made visible as `<CR>`):

```console
$ go run ./cmd/rish --tty ttyonocr-musl
A<CR>B
C<CR>D
E
F
done
```

Sockets work too — a musl program that runs a TCP loopback
connection inside one process (server and client), a socketpair,
and datagrams over a unix socket:

```console
$ go run ./cmd/rish sock-musl
port=52285
server got: ping
client got: pong
pair got: ab
dgram got: hello from /tmp/rish-tx.sock
```

The Web front-end works too — build it and serve the directory:

```console
$ cd web && ./build.sh
$ python3 -m http.server --directory web 8080
```

Open the page, run the built-in hello world, or pick a statically
linked RISC-V ELF (a static musl hello prints `Hello, musl!` in the
browser exactly as it does natively). The same page logic was
verified headlessly under Node.js during development.

The mobile binding cross-compiles for Android and iOS — the
verification this environment can do without the platform SDKs:

```console
$ CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build ./mobile
$ CGO_ENABLED=0 GOOS=ios GOARCH=arm64 go build ./mobile
```

With gomobile and the SDKs installed, `gomobile bind
-target=android ./mobile` and `gomobile bind -target=ios
./mobile` produce the AAR and XCFramework a native app links.

## Roadmap

1. ~~Enough RV64I to reach the first `ecall`, ELF loader, hello world~~
2. ~~Static musl hello world (more syscalls: `set_tid_address`, `set_robust_list`, …)~~
3. ~~Dynamic linking (`PT_INTERP`)~~
4. A filesystem, then BusyBox: ~~`cat`~~ → ~~`wc`~~ → ~~`gzip`~~ → ~~`ls`~~
5. ~~BusyBox shell on musl, then an Alpine rootfs~~
6. ~~RVC (compressed instructions) and RV64M/A/F/D as programs demand them~~
7. ~~Signals~~, ~~TTY~~, ~~`poll`~~, ~~sockets~~
8. Front-ends: ~~Web (Wasm)~~ first, then Android and iOS
   (~~binding package~~; the native apps are still to come)
9. Speed, last: threaded code or a JIT, once a shell runs

## Design rules

- **One working target at a time.** Pick the next program that should run,
  implement only what it needs, commit when it runs.
- **Small commits, English messages**, in the imperative mood:
  `Implement X`, `Add Y`, `Make Z work`, `Fix W`.
- **Primary sources only.** The RISC-V Unprivileged ISA manual and the
  Linux RISC-V syscall ABI are the references for every implementation
  decision.
- **Interpreter first.** iOS forbids JIT compilation for most apps, so the
  interpreter is the product, not a stopgap.

## License

MIT
