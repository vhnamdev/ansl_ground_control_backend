# ADR-008: Keycloak OIDC cho người dùng, credential riêng cho robot

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Cần IdP tự host, có RBAC theo nhóm, tách danh tính người và thiết bị (plan §11.2).

## Quyết định

Keycloak realm `orgcs`, public client `orgcs-web` (PKCE). Realm role là role ứng dụng, group (`groups` claim) là phạm vi robot. Backend kiểm tra JWT qua JWKS và kiểm tra `azp`. Robot không đăng nhập Keycloak mà dùng NATS user hoặc nkey riêng. Chế độ dev auth bị khoá ở production.

## Hệ quả

Realm export trong `deploy/keycloak` có user demo. Production phải xoá các user này và tắt direct access grants.
