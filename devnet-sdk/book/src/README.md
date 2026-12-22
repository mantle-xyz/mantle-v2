> ⚠️ **UNDER HEAVY DEVELOPMENT** ⚠️
>
> This documentation is actively being developed and may change frequently.

# Introduction

# Devnet SDK

Use the Devnet SDK to describe a devnet and connect to its services from the shell.

## Core Components

### 1. Devnet Descriptors

The descriptors package defines a standard interface for describing and interacting with devnets. It provides:

- Structured representation of devnet environments including L1 and L2 chains
- Service discovery and endpoint management
- Wallet and address management
- Standardized configuration for chain components (nodes, services, endpoints)

### 2. Shell Integration

The shell package provides a preconfigured shell environment for interacting with devnets. For example, you can quickly:

- Launch a shell with all environment variables set and run commands like `cast balance <address>` that automatically use the correct RPC endpoints
- Access chain-specific configuration like JWT secrets and contract addresses

This makes it easy to interact with your devnet without manually configuring tools or managing connection details.
