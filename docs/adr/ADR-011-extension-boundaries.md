# ADR-011: Extension boundaries (adapters and plugins)

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

New robots or sensors should not require changes to the core.

## Decision

The current extension points are `edge/adapter.Adapter` (a Go interface) and the capability-driven UI. A plugin SDK and a frontend extension registry are planned for Stage 13.

## Consequences

A new robot only needs an adapter and a registry record.
