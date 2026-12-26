# Clean-Room Protocol Specification

## 1. Health & Readiness
- `GET /healthz` -> `200 OK` `{"status":"ok"}`
- `GET /readyz` -> `200 OK` `{"status":"ready"}` (or `503 Service Unavailable` when PostgreSQL is unreachable)

## 2. Authentication & Profile
- `POST /api/v1/auth/guest`, `POST /api/v1/auth/bind`, `POST /api/v1/auth/login`, `POST /api/v1/auth/logout`
- `GET /api/v1/profile/me`, `PATCH /api/v1/profile/me`
- `POST /identity/2.0/access`, `POST /identity/2.0/refresh`, `GET /identity/2.0/time`
- `POST /identity/2.0/abid/validate/email`, `POST /identity/2.0/abid/register`, `POST /identity/2.0/abid/login`, `POST /identity/2.0/abid/reset/password`
- `POST /identity/2.0/guest/login`, `POST /identity/2.0/guest/register`, `POST /identity/2.0/guest/upgrade`
- `GET /identity/2.0/profile/own`, `POST /identity/2.0/profile/own`, `POST /identity/2.0/profile/nickname/validate`

## 3. Cloud Save & Friend State
- `GET /api/v1/saves`, `GET /api/v1/saves/{slot}`, `PUT /api/v1/saves/{slot}` (`If-Match` ETag concurrency)
- `GET /storage/1.0/state`, `POST /storage/1.0/state`
- `GET /storage/1.0/friendState` (queries `targetAccountId` / `accountId` / `accountIds` for friend `SaveData`)

## 4. Exient Nebula (`playerapi`, `teamapi`, `leaderboards`, `cloudstorage`, `messagingserver`)
- `playerapi/abk/1.0`: `generatekey`, `createplayer/{id}`, `checkkey/{id}`, `updateplayer/{id}`, `updateactive/{id}`, `setexternalid/{id}`, `getplayers`
- `teamapi/abk/1.0`: `createteam`, `getteam/{id}`, `findteam/{id}`, `findteamsbyexternalids`, `textsearch`, `avgscoresearch`, `membercountsearch`, `getteams`, `getteammembers/{id}`, `updateteam/{id}`, `deleteteam/{id}`, `addteammember/{id}`, `deleteteammember/{id}`, `inviteplayer/{id}`, `inviteme/{id}`, `acceptinvite/{id}`
- `leaderboards/abk/1.0`: `PostScore`, `IncrementScore`, `ListGlobalById`, `listglobal`, `MultiFindPlayer`, `FindPlayerAtScore`, `FindPlayerAtPercent`
- `cloudstorage/abk/1.0/{file}`: `HEAD`, `GET`, `PUT` (persisted on-demand in PostgreSQL)
- `messagingserver/abk/1.0`: `PUT /`, `POST /getusermessages`, `POST /markasread`, `POST /pushskynest`

## 5. Social, Remote Config & Telemetry
- `GET /identity/2.0/friends`, `POST /identity/2.0/friends`, `POST /identity/2.0/external/connect`, `POST /identity/2.0/upgrade`, `POST /identity/2.0/{network}/upgrade`
- `GET /fb/v2.0/me`, `GET /fb/v2.0/me/friends`, `GET /fb/v2.0/{id}`, `GET /fb/v2.0/{id}/picture`, `GET /fb/v2.0/avatar/{id}`
- `GET /configuration/1.0/sessions/my`, `GET /catalog/3.0/products`, `GET /assets/2.0/asset`, `GET /assets/2.0/files/{name}`, `GET /api/v1/config/{name}`
- `GET /messaging/1.0/actor/{handle}/message`, `POST /messaging/1.0/actor/{handle}/message`, `DELETE /messaging/1.0/actor/{handle}/message/{id}`
- `POST /collector/1.0/events`, `POST /api/v1/telemetry`
