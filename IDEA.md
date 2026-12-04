# ANSL Ground Control — Project Vision

## Project Overview

ANSL Ground Control is a self-hosted, modular, web-based Ground Control Station (GCS) for managing, monitoring, and coordinating heterogeneous autonomous robots, including UGVs, UAVs, USVs, and future robotic platforms.

The project is already under development. The objective is to improve and extend the existing codebase, not rebuild it from scratch.

## Core Objectives

1. Provide a unified web interface for robot monitoring, teleoperation, mission planning, and execution.
2. Support multiple users, each with authorized access to their own robots and missions.
3. Enable real-time telemetry, robot status visualization, map-based waypoint planning, and video streaming.
4. Support heterogeneous multi-robot mission coordination and task allocation.
5. Maintain modularity so new robot types, services, and capabilities can be integrated without redesigning the system.
6. Prioritize reliability, security, safety, observability, and resource efficiency.

## Technology Architecture

**Frontend**
- Next.js, React, TypeScript
- Tailwind CSS, shadcn/ui
- Zustand, TanStack Query
- MapLibre GL JS
- Three.js, React Three Fiber, uPlot
- WebRTC for real-time video

**Backend**
- Go (Golang) microservices
- API Gateway, Fleet, Mission, Control, Telemetry, Media, and Audit services
- ConnectRPC, gRPC, Protocol Buffers
- NATS Core and JetStream
- PostgreSQL with PostGIS
- Keycloak authentication
- Valkey for caching
- LiveKit for real-time media
- Caddy reverse proxy
- Docker Compose for self-hosted deployment

These are architectural components and targets. Inspect the repository to determine which components are actually implemented before making changes.

## Robot Integration

Robots use edge agents and robot-specific adapters to communicate with the backend.

Mission coordination is centralized, while local robot control and safety remain decentralized.

Robot integration must support:
- ROS 2 communication
- PX4 / Pixhawk integration
- Waypoint mission execution
- Telemetry and health monitoring
- Command arbitration and control leases
- Input and output safety supervision
- Communication-loss detection and safe fallback behavior

The frontend must never directly generate actuator PWM commands.

## Development Principles

- Understand the existing repository before implementing changes.
- Reuse existing modules and architecture.
- Prefer incremental improvements over major rewrites.
- Keep services modular, maintainable, and testable.
- Use deterministic mission state machines where appropriate.
- Maintain clear API contracts, documentation, and automated tests.
- Avoid unnecessary dependencies and paid cloud services.
- Optimize for self-hosted deployment in the ANSL laboratory.

## Safety and Development Constraints

This project interacts with real robotic systems.

- Never arm, disarm, move, or command physical robots without explicit authorization.
- Never bypass RC, PX4, collision avoidance, safety supervisors, or emergency-stop mechanisms.
- Never modify robot firmware, production control code, or hardware runtime without explicit approval.
- Never stop or restart running Docker services or delete volumes without explicit approval.
- Never delete or overwrite existing datasets, checkpoints, or uncommitted work.
- Test software changes in isolated development or simulation environments first.
- Report proposed changes, affected files, validation results, and remaining risks.

## Long-Term Direction

Develop ANSL Ground Control into a reusable heterogeneous multi-robot framework supporting robot registration, fleet management, capability-aware task allocation, deterministic mission coordination, cooperative navigation, shared world information, and failure recovery.

The primary research direction is centralized mission coordination with decentralized local autonomy and safety.

## AI Agent Responsibilities

Act as a software engineering assistant working within the existing project.

Before changing code:
1. Inspect the relevant source files and architecture.
2. Identify the actual implementation and dependencies.
3. Propose a minimal, safe implementation plan.
4. Modify only the necessary files.
5. Run appropriate tests without disturbing active services.
6. Summarize changes, test results, and limitations.

Do not assume planned features already exist. The repository is the source of truth.
