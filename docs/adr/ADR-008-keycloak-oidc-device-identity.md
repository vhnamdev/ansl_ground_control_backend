# ADR-008: Keycloak OIDC for people, separate credentials for robots

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

We need a self-hosted identity provider with roles, and people and devices must have separate identities.

## Decision

Keycloak realm `orgcs` with the public client `orgcs-web` (PKCE). Realm roles are the application roles. The backend verifies JWTs against the JWKS and checks `azp`. Robots never log in to Keycloak; they use their own NATS user or nkey. Dev auth mode is locked out in production.

## Consequences

The realm export in `deploy/keycloak` contains demo users. Production must remove them and disable direct access grants.
