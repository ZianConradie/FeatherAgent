# 🪶 FeatherAgent

**A lightweight, coding-focused AI agent with a powerful terminal and graphical interface.**

Build something. Break something. Make something better.

[![Latest Release](https://img.shields.io/github/v/release/ZianConradie/FeatherAgent?label=Latest%20Release)](https://github.com/ZianConradie/FeatherAgent/releases/latest)
[![License](https://img.shields.io/github/license/ZianConradie/FeatherAgent)](LICENSE)
[![GitHub Issues](https://img.shields.io/github/issues/ZianConradie/FeatherAgent)](https://github.com/ZianConradie/FeatherAgent/issues)

---

## Project instructions

FeatherAgent automatically reads project `AGENTS.md` and `FEATHER.md` files. Root instructions apply throughout the project. Nested files apply when a tool targets a file or working directory within their scope. When both formats exist in one directory, both are included with `FEATHER.md` taking precedence. Instructions refresh when files change and are scoped afresh for each turn.

Use `/instructions` in the local TUI, or ask the agent to use its `project_instructions` tool in GUI and headless sessions, to inspect active files. Project instructions are untrusted guidance. They cannot change system security rules, permission modes or approval requirements, and explicit user instructions take precedence.

## What is FeatherAgent?

FeatherAgent is a lightweight, coding-focused AI agent designed to help developers work directly with their codebases.

Rather than being just another chatbot, FeatherAgent gives language models access to a structured environment where they can inspect files, make changes, execute commands and coordinate more complex development tasks.

It provides multiple interfaces, a modular tool system and support for extending its capabilities.

## Features

### Multiple interfaces

- **Terminal UI:** A dedicated terminal-based coding environment.
- **Desktop GUI:** A graphical interface with tiled panes for managing agent activity.
- **Headless Gateway:** Run FeatherAgent as a background service and interact with it through its gateway API.

### Coding capabilities

- Read, create and edit files.
- Execute terminal commands.
- Search and explore codebases.
- Manage multiple tools and processes.
- Track tasks and development progress.
- Work with multiple agents through subagents.

### Extensible architecture

- Configurable model providers.
- Tool integrations.
- Model Context Protocol (MCP) support with on-demand discovery and lazy loading through `load_tool`.
- Skills for extending agent capabilities.
- Session persistence and management.

### Computer Use

The `computer_use` tool can inspect desktop capabilities, capture screenshots, and perform approved mouse and keyboard actions through native platform backends. Screenshots are kept in memory and delivered to compatible multimodal providers without being stored in session history. Sensitive desktop actions continue to use FeatherAgent's permission checks, and operating-system consent remains in force.

Wayland support depends on the compositor's XDG ScreenCast and RemoteDesktop portal support. On GNOME, an optional user-installed Shell extension provides the system-wide activity indicator and emergency Stop control. The Windows and macOS backends passed native automated qualification, but interactive Computer Use acceptance has not been completed on those platforms. See [Computer Use limitations](COMPUTER_USE.md) and [cross-platform status](CROSS_PLATFORM.md).

### FeatherBrowser

Starting with v0.7.0, FeatherAgent integrates FeatherBrowser, its companion browser engine.

This brings browser capabilities directly into the agent's environment, allowing it to work with web content alongside its existing development tools.

## Downloads

FeatherAgent provides native distribution packages for:

| Platform | Architecture |
|---|---|
| Linux | AMD64 |
| Windows | AMD64 |
| macOS | AMD64 (experimental) |
| macOS | ARM64 (experimental) |

**[Download the latest release](https://github.com/ZianConradie/FeatherAgent/releases/latest)**

See the release notes for installation instructions, platform-specific information and known limitations.

## Documentation

For setup instructions, configuration and technical information, explore the repository's documentation.

**[Browse the documentation](https://github.com/ZianConradie/FeatherAgent/tree/main/docs)**

## Community

Join the FeatherAgent community!

Discuss development, share projects, get help and connect with other developers.

**[Join the FeatherAgent Discord](YOUR_DISCORD_INVITE_LINK)**

Build something. Break something. Make something better. 🪶

## Contributing

Contributions, bug reports and suggestions are welcome.

- **Bug reports:** [Open an issue](https://github.com/ZianConradie/FeatherAgent/issues/new)
- **Feature requests:** [Open an issue](https://github.com/ZianConradie/FeatherAgent/issues/new)
- **Source code:** [Explore the repository](https://github.com/ZianConradie/FeatherAgent)

Please provide enough information for issues to be reproduced and understood.

## License

FeatherAgent is open-source software distributed under the license included in this repository.

---

<p align="center">
  Made with curiosity and a little bit of chaos. 🪶
</p>
