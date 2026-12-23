# How to contribute

Thank you for your interest in improving Go Bluetooth.

Please read these pages first. They apply to this repo too.

- [Contributing guide](https://tinygo.org/docs/guides/contributing/)
- [AI tool policy](https://tinygo.org/docs/guides/contributing/ai-tool-use/), if you use such tools

The rest of this page covers what is different for Go Bluetooth.

## Add a new API

Please open a GitHub issue before you start on a new feature. Someone else may already be working on it.

If your contribution includes a new API that does not exist yet for any Bluetooth stack, make sure it is portable.

- Ideally, add support for two different Bluetooth APIs at the same time, for example CoreBluetooth and BlueZ.
- If you cannot do that, explain why the feature also fits a different API. Include links to its documentation.

## Branches

Start your branch from `dev` and open the pull request against `dev`. The `release` branch has the latest released version.

## How to run tests

Run the unit tests.

```
go test ./ ./ble ./hci ./classic/...
```

Then build the examples for the systems your change affects.

| System | Command |
|--------|---------|
| Microcontrollers | `make smoketest-tinygo` |
| Linux | `make smoketest-linux` |
| Windows | `make smoketest-windows` |
| Browser | `make smoketest-wasm` |
| macOS, on a Mac | `make smoketest-macos` |

The microcontroller and browser builds need TinyGo. The Linux and Windows builds work from any system.
