# IBDM

`ibdm` is used to export data from various supported systems, manipulate them to conform to
various ITDs and send the results to the Mia-Platform Catalog.

## Why `ibdm`?

`ibdm` is the acronym for the [International Berthing and Docking Mechanism] that is the
ESA implementation of the International Docking System Standard for allowing different spacecraft
docking systems to operate between them.

And this binary is something like that, its purpose is to allow the connect heterogeneous external
system with their data structure to the Mia-Platform Catalog with user predefined ITDs that
are targeted to their needs and can hide complexities that are not needed or surface certain
values to use them more easily.

## EndUser Documentation

If you are here to know how to use `ibdm` in your system go to the
[`ibdm User Documentation`](./docs/README.md).

## Release Lines and Images

`ibdm` has two release lines:

| Line | Branch | Configured by | Moving image tag |
| --- | --- | --- | --- |
| 1.x | `v1/main` | a JSON configuration document | `latest` |
| 0.x | [`main`](https://github.com/mia-platform/ibdm/tree/main) | environment variables and flags | `stable` |

Images are published to `ghcr.io/mia-platform/ibdm` and `docker.io/miaplatform/ibdm`. The moving tags
follow the tip of their branch, so they can include changes not yet released. To run a release,
pin its tag, such as `1.0.0`, `1.0` or `0.21`.

To move a setup from 0.x to 1.x, follow
[How to Upgrade to v1.0.0](./docs/how-to/005_upgrading-to-v1.0.0.md).

## Development Setup

If you want to contribute or develop `ibdm` you need the following programs installed on your
machine:

- golang 1.27+
- gnumake

We recommend to [install golang] following the official guide for your operating system or use a
version manager tool like [gvm], [asdf-vm] or [mise-en-place].

### Build the Binary

After you have clone or downloaded the source code on your machine you can run `make build` for
building the binary for your machine. The result of the build can be found in the `bin` folder
at the root of the repository.  
You can find the binary at `bin/<operating-system>/<architecture>/ibdm`.

### Running Tests

To run the test suite you can use the command `make test` or `make test-coverage` to also see
the test coverage of the various modules.

## Contributing

To contribute back to the project please follow the guidelines in [CONTRIBUTING.md](/CONTRIBUTING.md).

## License

`ibdm` is licensed under [AGPL-3.0-only](./LICENSE). For Commercial and other exceptions please read
[LICENSING.md](./LICENSING.md)

[International Berthing and Docking Mechanism]: https://en.wikipedia.org/wiki/International_Berthing_and_Docking_Mechanism
[install golang]: https://go.dev/doc/install
[gvm]: https://github.com/moovweb/gvm
[asdf-vm]: https://asdf-vm.com
[mise-en-place]: https://mise.jdx.dev
