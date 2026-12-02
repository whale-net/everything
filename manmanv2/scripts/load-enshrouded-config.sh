#!/usr/bin/env bash
set -euo pipefail

# Load a sknnr/enshrouded-dedicated-server GameConfig for manmanv2.
# Requires: grpcurl, python3
#
# Usage: ./scripts/load-enshrouded-config.sh [OPTIONS]
#
# Options:
#   --grpc-url=HOST:PORT      GRPC API endpoint (default: localhost:50052)
#   --api-endpoint=HOST:PORT  Alias for --grpc-url
#   --game-name=NAME          Game name (default: Enshrouded)
#   --config-name=NAME        Config name (default: Default)
#   --image=IMAGE             Docker image (default: sknnr/enshrouded-dedicated-server:latest)
#   --port=PORT               Internal & default host UDP game/query port (default: 15637)
#   --steam-port=PORT         Internal & default host UDP Steam query port (default: 27015)
#   --host-port-game=PORT     Override host UDP port bound to container game port (default: --port)
#   --host-port-steam=PORT    Override host UDP port bound to container Steam port (default: --steam-port)
#   --password=PASS           Server password (default: empty / public)
#   --tls                     Use TLS for GRPC connection (auto-detected for port 443)
#   --insecure                Use insecure TLS (skip certificate verification)
#   --help                    Show this help message

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=common.sh
source "${SCRIPT_DIR}/common.sh"

# Default values (can be overridden by env vars or CLI args)
CONTROL_API_ADDR="${CONTROL_API_ADDR:-localhost:50052}"
GAME_NAME="${GAME_NAME:-Enshrouded}"
GAME_CONFIG_NAME="${GAME_CONFIG_NAME:-Default}"
IMAGE="${IMAGE:-sknnr/enshrouded-dedicated-server:latest}"
GAME_PORT="${GAME_PORT:-15637}"
STEAM_PORT="${STEAM_PORT:-27015}"
HOST_PORT_GAME="${HOST_PORT_GAME:-}"
HOST_PORT_STEAM="${HOST_PORT_STEAM:-}"
SERVER_PASSWORD="${SERVER_PASSWORD:-}"
USE_TLS="${USE_TLS:-auto}"
INSECURE_TLS="${INSECURE_TLS:-false}"

# Parse arguments
for arg in "$@"; do
  case $arg in
    --grpc-url=*|--api-endpoint=*)
      CONTROL_API_ADDR="${arg#*=}"
      shift
      ;;
    --game-name=*)
      GAME_NAME="${arg#*=}"
      shift
      ;;
    --config-name=*)
      GAME_CONFIG_NAME="${arg#*=}"
      shift
      ;;
    --image=*)
      IMAGE="${arg#*=}"
      shift
      ;;
    --port=*)
      GAME_PORT="${arg#*=}"
      shift
      ;;
    --steam-port=*)
      STEAM_PORT="${arg#*=}"
      shift
      ;;
    --host-port-game=*)
      HOST_PORT_GAME="${arg#*=}"
      shift
      ;;
    --host-port-steam=*)
      HOST_PORT_STEAM="${arg#*=}"
      shift
      ;;
    --password=*)
      SERVER_PASSWORD="${arg#*=}"
      shift
      ;;
    --tls)
      USE_TLS="true"
      shift
      ;;
    --insecure)
      INSECURE_TLS="true"
      shift
      ;;
    --help)
      head -n 22 "$0" | tail -n +4 | sed 's/^# //' | sed 's/^#$//'
      exit 0
      ;;
    *)
      echo "Unknown option: $arg"
      echo "Run with --help for usage information"
      exit 1
      ;;
  esac
done

HOST_PORT_GAME="${HOST_PORT_GAME:-${GAME_PORT}}"
HOST_PORT_STEAM="${HOST_PORT_STEAM:-${STEAM_PORT}}"

resolve_tls

echo ""
echo "════════════════════════════════════════════════════"
echo "  Loading Enshrouded Configuration"
echo "════════════════════════════════════════════════════"
echo "GRPC API:   ${CONTROL_API_ADDR}"
echo "TLS:        ${USE_TLS}"
echo "Game:       ${GAME_NAME}"
echo "Config:     ${GAME_CONFIG_NAME}"
echo "Image:      ${IMAGE}"
echo "Host ports: ${HOST_PORT_GAME} (UDP -> ${GAME_PORT}), ${HOST_PORT_STEAM} (UDP -> ${STEAM_PORT})"
echo ""

require_grpcurl
setup_auth
test_api_connectivity

game_id="$(find_game_id_by_name "${GAME_NAME}")"

if [[ -z "${game_id}" ]]; then
  echo "Creating game '${GAME_NAME}'..."
  create_game_payload="$(cat <<EOF
{
  "name": "${GAME_NAME}",
  "steam_app_id": "2278520",
  "metadata": {
    "genre": "Survival Action RPG",
    "publisher": "Keen Games",
    "tags": ["enshrouded", "survival", "rpg", "coop"]
  }
}
EOF
)"
  create_game_json="$(grpc_call "${CONTROL_API_ADDR}" "manman.v1.ManManAPI/CreateGame" "${create_game_payload}" || true)"
  game_id="$(python3 -c 'import json,sys; data=json.loads(sys.stdin.read() or "{}"); game=data.get("game", {}); print(game.get("game_id") or game.get("gameId") or "")' <<< "${create_game_json}")"
fi

if [[ -z "${game_id}" ]]; then
  echo "Game already exists or create failed; re-listing..."
  game_id="$(find_game_id_by_name "${GAME_NAME}")"
  if [[ -z "${game_id}" ]]; then
    echo "Failed to resolve game_id"
    exit 1
  fi
fi

config_id="$(find_config_id_by_name "${game_id}" "${GAME_CONFIG_NAME}")"

if [[ -z "${config_id}" ]]; then
  echo "Creating game config '${GAME_CONFIG_NAME}' for game_id=${game_id}..."
  create_config_payload="$(cat <<EOF
{
  "game_id": ${game_id},
  "name": "${GAME_CONFIG_NAME}",
  "image": "${IMAGE}",
  "args_template": "",
  "env_template": {
    "SERVER_NAME": "ManManV2 Enshrouded",
    "SERVER_PASSWORD": "${SERVER_PASSWORD}",
    "PORT": "${GAME_PORT}",
    "STEAM_PORT": "${STEAM_PORT}",
    "SERVER_SLOTS": "16",
    "SERVER_IP": "0.0.0.0",
    "EXTERNAL_CONFIG": "0"
  },
  "entrypoint": [],
  "command": []
}
EOF
)"
  create_config_json="$(grpc_call "${CONTROL_API_ADDR}" "manman.v1.ManManAPI/CreateGameConfig" "${create_config_payload}" || true)"
  config_id="$(python3 -c 'import json,sys; data=json.loads(sys.stdin.read() or "{}"); config=data.get("config", {}); print(config.get("config_id") or config.get("configId") or "")' <<< "${create_config_json}")"
fi

if [[ -z "${config_id}" ]]; then
  echo "Config already exists or create failed; re-listing..."
  config_id="$(find_config_id_by_name "${game_id}" "${GAME_CONFIG_NAME}")"
  if [[ -z "${config_id}" ]]; then
    echo "Failed to resolve config_id"
    exit 1
  fi
fi

# Named volumes so Docker initializes ownership from the image (UID/GID 10000).
# Keeping install and savegame separate avoids re-downloading on restart and keeps backups small.
ensure_named_volume() {
  local vol_name="$1"
  local container_path="$2"
  local description="$3"

  local create_volume_payload
  create_volume_payload="$(cat <<EOF
{
  "config_id": ${config_id},
  "name": "${vol_name}",
  "description": "${description}",
  "container_path": "${container_path}",
  "host_subpath": "",
  "volume_type": "named",
  "read_only": false
}
EOF
)"
  local volume_result
  volume_result="$(grpc_call "${CONTROL_API_ADDR}" "manman.v1.ManManAPI/CreateGameConfigVolume" "${create_volume_payload}" 2>&1 || true)"
  if echo "${volume_result}" | grep -q "duplicate key\|already exists"; then
    local existing_volumes volume_info volume_id volume_type
    existing_volumes="$(grpc_call "${CONTROL_API_ADDR}" "manman.v1.ManManAPI/ListGameConfigVolumes" "{\"config_id\": ${config_id}}" 2>/dev/null || true)"
    volume_info="$(python3 -c 'import json,sys; data=json.loads(sys.stdin.read() or "{}");
for v in data.get("volumes", []):
    if v.get("name") == sys.argv[1]:
        vid = v.get("volumeId") or v.get("volume_id") or ""
        vtype = v.get("volumeType") or v.get("volume_type") or ""
        print(f"{vid}|{vtype}")
        break' "${vol_name}" <<< "${existing_volumes}")"
    volume_id="${volume_info%%|*}"
    volume_type="${volume_info#*|}"
    if [[ -n "${volume_id}" && "${volume_type}" != "named" ]]; then
      echo "  Updating volume '${vol_name}' (id=${volume_id}) from '${volume_type}' to 'named'..."
      local update_volume_payload
      update_volume_payload="$(cat <<EOF
{
  "volume_id": ${volume_id},
  "name": "${vol_name}",
  "description": "${description}",
  "container_path": "${container_path}",
  "host_subpath": "",
  "volume_type": "named",
  "read_only": false
}
EOF
)"
      grpc_call "${CONTROL_API_ADDR}" "manman.v1.ManManAPI/UpdateGameConfigVolume" "${update_volume_payload}" >/dev/null
      echo "  ✔ Updated volume '${vol_name}' to named"
    else
      echo "  Volume '${vol_name}' already exists for this config (skipped)"
    fi
  elif echo "${volume_result}" | grep -q "volume"; then
    echo "  ✔ Created named volume '${vol_name}' for GameConfig"
  else
    echo "  Warning: Unexpected response from volume creation for '${vol_name}'"
  fi
}

echo "Ensuring Enshrouded named volumes exist for config..."
ensure_named_volume "enshrouded-install" "/home/steam/enshrouded" "Named volume for Enshrouded server installation and config mounted to /home/steam/enshrouded in container"
ensure_named_volume "enshrouded-savegame" "/home/steam/enshrouded/savegame" "Named volume for Enshrouded world savegame mounted to /home/steam/enshrouded/savegame in container"

echo "✔ Game ID: ${game_id}"
echo "✔ Config ID: ${config_id}"

echo "Checking if config is deployed to default server..."
sgc_id="$(find_sgc_id "${config_id}")"

if [[ -z "${sgc_id}" ]]; then
  echo "Deploying config to default server with port bindings..."
  deploy_payload="$(cat <<EOF
{
  "server_id": 1,
  "game_config_id": ${config_id},
  "port_bindings": [
    {
      "container_port": ${GAME_PORT},
      "host_port": ${HOST_PORT_GAME},
      "protocol": "UDP"
    },
    {
      "container_port": ${STEAM_PORT},
      "host_port": ${HOST_PORT_STEAM},
      "protocol": "UDP"
    }
  ]
}
EOF
)"
  deploy_json="$(grpc_call "${CONTROL_API_ADDR}" "manman.v1.ManManAPI/DeployGameConfig" "${deploy_payload}" 2>&1 || true)"

  if echo "${deploy_json}" | grep -qi "error\|failed"; then
    echo "  ⚠️  Deploy failed (may already exist or port conflict)"
    echo "  Checking if SGC was created..."
    sgc_id="$(find_sgc_id "${config_id}")"
    if [[ -n "${sgc_id}" ]]; then
      echo "  ✔ Found existing SGC ID: ${sgc_id}"
    else
      echo "  ✗ Could not find or create SGC"
      echo "  Error details: $(echo "${deploy_json}" | head -5)"
    fi
  else
    sgc_id="$(python3 -c 'import json,sys; data=json.loads(sys.stdin.read() or "{}"); config=data.get("config", {}); print(config.get("serverGameConfigId") or config.get("sgc_id") or "")' <<< "${deploy_json}")"
    echo "  ✔ Deployed to server as SGC ID: ${sgc_id}"
  fi
else
  echo "Config already deployed as SGC ID: ${sgc_id}"
  echo "Updating port bindings..."
  update_payload="$(cat <<EOF
{
  "server_game_config_id": ${sgc_id},
  "port_bindings": [
    {
      "container_port": ${GAME_PORT},
      "host_port": ${HOST_PORT_GAME},
      "protocol": "UDP"
    },
    {
      "container_port": ${STEAM_PORT},
      "host_port": ${HOST_PORT_STEAM},
      "protocol": "UDP"
    }
  ],
  "update_paths": ["port_bindings"]
}
EOF
)"
  update_result="$(grpc_call "${CONTROL_API_ADDR}" "manman.v1.ManManAPI/UpdateServerGameConfig" "${update_payload}" 2>&1 || true)"
  if echo "${update_result}" | grep -qi "error"; then
    echo "  ⚠️  Update failed (SGC may be unchanged)"
  else
    echo "  ✔ Port bindings updated"
  fi
fi

echo ""
echo "✔ Setup complete!"
echo ""
echo "Summary:"
echo "  Game ID:   ${game_id}"
echo "  Config ID: ${config_id}"
if [[ -n "${sgc_id}" && "${sgc_id}" != "null" ]]; then
  echo "  SGC ID:    ${sgc_id}"
  echo ""
  echo "Port Bindings:"
  echo "  ${GAME_PORT}/UDP (container) -> ${HOST_PORT_GAME}/UDP (host) — Enshrouded game/query port"
  echo "  ${STEAM_PORT}/UDP (container) -> ${HOST_PORT_STEAM}/UDP (host) — Enshrouded Steam query port"
else
  echo "  SGC ID:    (not created - may already exist or port conflict)"
fi
echo ""
echo "Next steps:"
echo "  1. Set SERVER_PASSWORD env var if you want a password-protected server"
echo "  2. Adjust SERVER_SLOTS (max 16) or SERVER_NAME as needed"
echo "  3. Ensure /home/steam/enshrouded/savegame is writable by UID/GID 10000 in the container"
echo ""
