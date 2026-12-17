# `kona-host`

kona-host is a CLI application that runs the [pre-image server][p-server] for a [client program][client-program].

> **`[MANTLE]`** Mantle removed the client program (`kona/bin/client`), the `super` (interop) mode and
> native mode when the executor moved to evm2 (`rust/MANTLE_CHANGES.md` §3.16). The host runs
> only as `single --server`, which is how op-succinct drives it; `--native` exits with an error.

## Modes

**Host Modes**

| Mode     | Description                                          |
|----------|------------------------------------------------------|
| `single` | Runs the preimage server for a single-chain program. |

**Preimage Server Modes**

| Mode     | Description                                                                                                                                                                             |
| -------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `server` | Starts with the preimage server only, expecting the client program to have been invoked by the host process. This mode is intended for use by the FPVM when running the client program. |
| `native` | Not supported on Mantle (see above): the host exits with an error.                                                                                                                      |

## Usage

```txt
kona-host is a CLI application that runs the Kona pre-image server. It runs in server mode: the
host runs the pre-image server and waits for the client program in the parent process to request
pre-images. Native mode, which ran the client program in process, is not supported.

Usage: kona-host [OPTIONS] <COMMAND>

Commands:
  single  Run the host in single-chain mode
  help    Print this message or the help of the given subcommand(s)

Options:
  -v, --v...     Verbosity level (0-2)
  -h, --help     Print help
  -V, --version  Print version
```

[p-server]: https://specs.optimism.io/fault-proof/index.html#pre-image-oracle
[client-program]: https://specs.optimism.io/fault-proof/index.html#fault-proof-program
