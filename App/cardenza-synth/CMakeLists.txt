cmake_minimum_required(VERSION 3.20)
project(CardenzaC1Slim VERSION 0.3.0 LANGUAGES C CXX)
set(C1_APP_VERSION "${PROJECT_VERSION}" CACHE STRING "Application version string")

set(CMAKE_C_STANDARD 11)
set(CMAKE_C_STANDARD_REQUIRED ON)
set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if(EXISTS "${CMAKE_CURRENT_LIST_DIR}/third_party/CardenzaSynth/CMakeLists.txt")
    set(_default_cardenza_root "${CMAKE_CURRENT_LIST_DIR}/third_party/CardenzaSynth")
else()
    set(_default_cardenza_root "${CMAKE_CURRENT_LIST_DIR}/../../.scratch/CardenzaSynth")
endif()

set(CARDENZA_SYNTH_ROOT "${_default_cardenza_root}"
    CACHE PATH "Path to cloned 203-Systems/CardenzaSynth repository")
set(C1SLIM_ROOT "${CMAKE_CURRENT_LIST_DIR}/../.."
    CACHE PATH "Path to c1slim workspace root")

if(NOT EXISTS "${CARDENZA_SYNTH_ROOT}/CMakeLists.txt")
    message(FATAL_ERROR
        "CardenzaSynth not found at ${CARDENZA_SYNTH_ROOT}.\n"
        "Clone upstream with submodules first:\n"
        "  git clone --recursive https://github.com/203-Systems/CardenzaSynth.git third_party/CardenzaSynth\n"
        "  (tested commit: 9fdc9b32221a49aa259d4857ece1909b0a18f062)\n"
        "Or pass -DCARDENZA_SYNTH_ROOT=/path/to/CardenzaSynth.")
endif()
if(NOT EXISTS "${CARDENZA_SYNTH_ROOT}/Library/third_party/amy/src/amy.c")
    message(FATAL_ERROR "AMY submodule missing under ${CARDENZA_SYNTH_ROOT}/Library/third_party/amy")
endif()
if(NOT EXISTS "${CARDENZA_SYNTH_ROOT}/Devices/Cardenza/CardenzaHAL/system/settings_logic.cpp")
    message(FATAL_ERROR "CardenzaHAL submodule missing under ${CARDENZA_SYNTH_ROOT}/Devices/Cardenza/CardenzaHAL")
endif()

option(C1_BUILD_TESTS "Build host unit tests" ON)
option(C1_STATIC_MIPS "Link statically for C1-Slim MIPS32r2 with pthread symbol extraction" OFF)

# Read upstream version & source lists.
include("${CARDENZA_SYNTH_ROOT}/cmake/FirmwareVersion.cmake")
cardenza_read_firmware_version("${CARDENZA_SYNTH_ROOT}" CARDENZA_VERSION)
set(CARDENZA_GROOVE_UI ON)
add_compile_definitions(CARDENZA_GROOVE_UI=1)
include("${CARDENZA_SYNTH_ROOT}/cmake/CardenzaSynthSourceLists.cmake")
include("${CARDENZA_SYNTH_ROOT}/cmake/EmbeddedFile.cmake")

# ---- AMY C Synth Library ----
set(AMY_SRC_DIR "${CARDENZA_SYNTH_ROOT}/Library/third_party/amy/src")
cardenza_collect_amy_c_sources("${CARDENZA_SYNTH_ROOT}" cardenza_amy_sources)
add_library(CardenzaAmy STATIC ${cardenza_amy_sources})
target_include_directories(CardenzaAmy PUBLIC
    "${AMY_SRC_DIR}"
    "${CARDENZA_SYNTH_ROOT}"
)
target_compile_definitions(CardenzaAmy PUBLIC
    AMY_WAVETABLE
    AMY_NO_MINIAUDIO
)
target_compile_options(CardenzaAmy PRIVATE
    $<$<COMPILE_LANGUAGE:C>:-Wno-unused-parameter>
    $<$<COMPILE_LANGUAGE:C>:-Wno-sign-compare>
    $<$<COMPILE_LANGUAGE:C>:-Wno-missing-field-initializers>
    $<$<COMPILE_LANGUAGE:C>:-Wno-float-conversion>
)
target_link_libraries(CardenzaAmy PUBLIC m pthread)

# ---- C1-Slim Device Layer (Device, DeviceAudio, Storage) ----
add_library(CardenzaC1Device STATIC
    src/c1_device.cpp
    src/c1_audio.cpp
    src/c1_storage.cpp
    "${CARDENZA_SYNTH_ROOT}/Devices/Cardenza/CardenzaHAL/storage/app_dir_logic.cpp"
    "${CARDENZA_SYNTH_ROOT}/Devices/Cardenza/CardenzaHAL/system/settings_logic.cpp"
)
target_include_directories(CardenzaC1Device PUBLIC
    "${CMAKE_CURRENT_LIST_DIR}/src"
    "${CARDENZA_SYNTH_ROOT}"
    "${CARDENZA_SYNTH_ROOT}/Devices/Cardenza/CardenzaHAL"
)
target_link_libraries(CardenzaC1Device PUBLIC pthread)

# ---- Cardenza Portable Core (OS + SynthRuntime + SynthCore + SynthApp) ----
cardenza_collect_common_cpp_sources("${CARDENZA_SYNTH_ROOT}" cardenza_common_sources)
add_library(CardenzaCore STATIC ${cardenza_common_sources})
cardenza_target_build_info(CardenzaCore "${CARDENZA_SYNTH_ROOT}")
cardenza_target_first_run_demo(CardenzaCore "${CARDENZA_SYNTH_ROOT}")
target_include_directories(CardenzaCore PUBLIC
    "${CARDENZA_SYNTH_ROOT}"
)
target_compile_options(CardenzaCore PRIVATE
    $<$<COMPILE_LANGUAGE:CXX>:-Wno-unused-parameter>
)
target_link_libraries(CardenzaCore PUBLIC
    CardenzaAmy
    CardenzaC1Device
)

# ---- C1-Slim Bundled CJK Bitmap Font + IME C17 SDK ----
add_library(C1SlimUiSupport STATIC
    src/c1_ime_layout.c
    "${C1SLIM_ROOT}/C1ancher/src/pkg/text.c"
    "${C1SLIM_ROOT}/term-ime/integration/c1_ime_client.c"
)
target_include_directories(C1SlimUiSupport PUBLIC
    "${CMAKE_CURRENT_LIST_DIR}/src"
    "${C1SLIM_ROOT}/C1ancher/src"
    "${C1SLIM_ROOT}/C1ancher/src/pkg"
    "${C1SLIM_ROOT}/term-ime/integration"
)
target_compile_definitions(C1SlimUiSupport PRIVATE _POSIX_C_SOURCE=200809L _GNU_SOURCE)

# ---- C1-Slim Application Layer (EPD, Input, IME, Music Box Guide, Renderer) ----
add_library(CardenzaC1App STATIC
    src/c1_epd.cpp
    src/c1_input.cpp
    src/c1_ime.cpp
    src/c1_music_box.cpp
    src/c1_render.cpp
    src/c1_labels.cpp
    src/c1_samples.cpp
)
target_include_directories(CardenzaC1App PUBLIC
    "${CMAKE_CURRENT_LIST_DIR}/src"
    "${CARDENZA_SYNTH_ROOT}"
)
target_link_libraries(CardenzaC1App PUBLIC
    CardenzaCore
    C1SlimUiSupport
)

# ---- Main Executable ----
add_executable(cardenza-synth src/main.cpp)
target_compile_definitions(cardenza-synth PRIVATE C1_APP_VERSION="${C1_APP_VERSION}")
target_link_libraries(cardenza-synth PRIVATE
    CardenzaC1App
)

# GCC 10 static libstdc++/gthread weak pthread symbols extraction for glibc >= 2.34
if(C1_STATIC_MIPS)
    file(STRINGS "${C1SLIM_ROOT}/term-ime/integration/mips/pthread-symbols.txt" _pthread_syms)
    foreach(_sym IN LISTS _pthread_syms)
        string(STRIP "${_sym}" _sym)
        if(_sym STREQUAL "" OR _sym MATCHES "^#")
            continue()
        endif()
        target_link_options(cardenza-synth PRIVATE "-Wl,-u,${_sym}")
    endforeach()
    target_link_options(cardenza-synth PRIVATE
        -static
        -Wl,--gc-sections
        -Wl,-z,noexecstack,-z,relro,-z,now
    )
endif()

# ---- Host Tests ----
if(C1_BUILD_TESTS AND NOT CMAKE_CROSSCOMPILING)
    enable_testing()
    add_executable(test_c1_cardenza tests/test_c1_cardenza.cpp)
    target_link_libraries(test_c1_cardenza PRIVATE CardenzaC1App)
    add_test(NAME test_c1_cardenza COMMAND test_c1_cardenza)
endif()
