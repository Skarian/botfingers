// NimBLE's settings, put in front of every file of the build (`-include`), so that NimBLE-Arduino's own sources and
// link.cpp see the same ones. The core's sdkconfig.h defines them for its own Bluetooth library and would override plain
// -D flags; it is `#pragma once`, so load it here first and then override it. link.cpp checks the result.
#pragma once
#include "sdkconfig.h"

// Buffers: a waiting report or reply holds 2-3 until the radio takes it.
#undef CONFIG_BT_NIMBLE_MSYS_1_BLOCK_COUNT
#define CONFIG_BT_NIMBLE_MSYS_1_BLOCK_COUNT 64
#undef CONFIG_BT_NIMBLE_MSYS_1_BLOCK_SIZE
#define CONFIG_BT_NIMBLE_MSYS_1_BLOCK_SIZE 320
// The second pool only serves requests larger than the first one's blocks: there are none.
#undef CONFIG_BT_NIMBLE_MSYS_2_BLOCK_COUNT
#define CONFIG_BT_NIMBLE_MSYS_2_BLOCK_COUNT 0
#undef CONFIG_BT_NIMBLE_TRANSPORT_ACL_FROM_LL_COUNT
#define CONFIG_BT_NIMBLE_TRANSPORT_ACL_FROM_LL_COUNT 24
#undef CONFIG_BT_NIMBLE_ATT_PREFERRED_MTU
#define CONFIG_BT_NIMBLE_ATT_PREFERRED_MTU 517

// No logs of its own (5: none, for the host; 0: none, for the C++ library).
#undef CONFIG_BT_NIMBLE_LOG_LEVEL
#undef CONFIG_BT_NIMBLE_LOG_LEVEL_INFO
#define CONFIG_BT_NIMBLE_LOG_LEVEL 5
#define CONFIG_NIMBLE_CPP_LOG_LEVEL 0

// Room for several paired iPads: with 3, a new one pushed out the oldest.
#undef CONFIG_BT_NIMBLE_MAX_BONDS
#define CONFIG_BT_NIMBLE_MAX_BONDS 8
#define MYNEWT_VAL_BLE_STORE_MAX_BONDS 8
#undef CONFIG_BT_NIMBLE_MAX_CCCDS
#define CONFIG_BT_NIMBLE_MAX_CCCDS 48
#define MYNEWT_VAL_BLE_STORE_MAX_CCCDS 48

// Extended advertising takes about 9 KB of internal RAM more.
#undef CONFIG_BT_NIMBLE_EXT_ADV
#define CONFIG_BT_NIMBLE_EXT_ADV 0

// The host sizes some arrays for MAX_CONNECTIONS + 1 connection numbers, but the controller also counts advertising and
// scanning activities: with those on, a connection got a number past the arrays' end and crashed the board. Without the
// observer role (we never scan) every number fits. link.cpp keeps two connections at most.
#undef CONFIG_BT_NIMBLE_MAX_CONNECTIONS
#define CONFIG_BT_NIMBLE_MAX_CONNECTIONS 5
#undef CONFIG_NIMBLE_ROLE_OBSERVER  // else nimconfig_rename.h redefines the one below as empty
#undef CONFIG_BT_NIMBLE_ROLE_OBSERVER
#define CONFIG_BT_NIMBLE_ROLE_OBSERVER 0
