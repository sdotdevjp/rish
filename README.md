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

Day 1. What works:

- RV64I interpreter: OP / OP-IMM / loads / stores / branches / JAL / JALR /
  LUI / AUIPC / `ecall` / `ebreak`
- Flat guest memory with checked load/store at every width
- ELF64 loader for little-endian RISC-V (static binaries; `PT_INTERP` is
  reported, not yet followed)
- Linux syscall layer (RISC-V ABI): `write`, `read` (EOF only), `exit`,
  `exit_group`, `brk`; anything else returns `-ENOSYS`
- A built-in guest program that prints `Hello, world!` through a raw
  `write` ecall, with no libc involved

```console
$ go run ./cmd/rish
Hello, world!
$ go test ./...
```

With a static RISC-V ELF as an argument, `rish` loads and runs it instead:

```console
$ go run ./cmd/rish path/to/program
```

## Roadmap

1. ~~Enough RV64I to reach the first `ecall`, ELF loader, hello world~~
2. Static musl hello world (more syscalls: `set_tid_address`, `set_robust_list`, …)
3. Dynamic linking (`PT_INTERP`)
4. A filesystem, then BusyBox: `cat` → `wc` → `gzip` → `ls`
5. BusyBox shell on musl, then an Alpine rootfs
6. RVC (compressed instructions) and RV64M/A/F/D as programs demand them
7. Signals, TTY, `poll`, sockets
8. Front-ends: Web (Wasm) first, then Android and iOS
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
