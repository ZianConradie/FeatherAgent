//! FeatherAgent's stripped-down RTK fork.
//!
//! Only the command-specific output filters and the stdin `pipe` entry point
//! are retained from upstream. See `ATTRIBUTION.md` and `LICENSE`.

mod cmds;
mod core;
mod parser;

// The filter implementations refer to their modules through these crate-root
// aliases (upstream `lib.rs` re-exports them the same way).
use cmds::dotnet::{binlog, dotnet_format_report, dotnet_trx};
use cmds::git::git_cmd;
use cmds::go::golangci_cmd;
use cmds::js::prettier_cmd;
use cmds::python::{mypy_cmd, ruff_cmd};
use cmds::system::{json_cmd, log_cmd};

use clap::{Parser, Subcommand};

#[derive(Parser)]
#[command(
    name = "feather-rtk",
    version,
    about = "Stripped-down RTK output compressor for FeatherAgent"
)]
struct Cli {
    #[command(subcommand)]
    command: Commands,
}

#[derive(Subcommand)]
enum Commands {
    /// Compress stdin using a command-specific filter (or auto-detection).
    Pipe {
        /// Filter name, for example go-test, git-diff or grep.
        #[arg(short, long)]
        filter: Option<String>,
        /// Copy stdin to stdout unchanged.
        #[arg(long)]
        passthrough: bool,
    },
}

/// Runs the command line and returns the process exit code.
pub fn entry() -> i32 {
    let cli = Cli::parse();
    let result = match cli.command {
        Commands::Pipe {
            filter,
            passthrough,
        } => cmds::system::pipe_cmd::run(filter.as_deref(), passthrough),
    };
    match result {
        Ok(()) => 0,
        Err(error) => {
            eprintln!("feather-rtk: {error:#}");
            1
        }
    }
}
