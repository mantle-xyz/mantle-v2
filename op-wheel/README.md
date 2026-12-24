# `op-wheel`

Issues: [monorepo](https://github.com/ethereum-optimism/optimism/issues?q=is%3Aissue%20state%3Aopen%20label%3AA-op-wheel)

Pull requests: [monorepo](https://github.com/ethereum-optimism/optimism/pulls?q=is%3Aopen+is%3Apr+label%3AA-op-wheel)

`op-wheel` is a CLI tool to direct the engine one way or the other with Engine API routines.

It was named the "wheel" because of two reasons:
- Figuratively, it allows to steer the stack, an interface for a *driver* (like the op-node sub-component) to control the execution *engine*.
- Idiomatically, like the Unix wheel-bit and its slang origins: empower a user to execute restricted commands, or more generally just someone with great power or influence.

## Quickstart

### Engine utils

Engine API commands to build/reorg/rewind/finalize/copy blocks.

Each sub-command dials the engine API endpoint (with provided JWT secret) and then runs the action.

To run:
```bash
go run ./op-wheel/cmd engine --help
```

## Usage

### Build from source

```bash
# from op-wheel dir:
just op-wheel
./bin/op-wheel --help
```

### Run from source

```bash
# from op-wheel dir:
go run ./cmd --help
```

### Build docker image

See `op-wheel` docker-bake target.

## Inspecting and copying payloads

Run `engine status` to inspect the destination before making changes.
Check that both endpoints serve the same chain and that the destination
has the parent of the block you want to import.

- `engine copy-payload` submits the selected block via `newPayload` without changing forkchoice.
- `engine copy` imports the source head and updates the destination's head, safe and finalized blocks.

## Testing

From the repository root, run `go test ./op-wheel/...`.
