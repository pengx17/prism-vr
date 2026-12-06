cmake_minimum_required(VERSION 3.22.1)
project(prismvr LANGUAGES C CXX)

find_package(OpenXR REQUIRED CONFIG)

set(PRISM_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../../../../..")
if(NOT DEFINED INVAR_DIR)
    if(EXISTS "$ENV{HOME}/.local/src/invar")
        set(INVAR_DIR "$ENV{HOME}/.local/src/invar")
    else()
        set(INVAR_DIR "${PRISM_ROOT}/../invar")
    endif()
endif()

if(NOT DEFINED PION_RT_ANDROID_LIB)
    set(PION_RT_ANDROID_LIB "$ENV{HOME}/.local/src/pion/out/libpionrt_android_arm64.a")
endif()

if(NOT DEFINED PRISM_UI_LIB)
    set(PRISM_UI_LIB "${PRISM_ROOT}/build/android_arm64/libprism_ui.a")
endif()

add_library(prismvr SHARED
    prism_xr.cpp
    prism_invar_host.c
    "${INVAR_DIR}/packages/hostapi/native/wake_bridge.c"
)

target_include_directories(prismvr PRIVATE
    "${CMAKE_CURRENT_SOURCE_DIR}"
)

target_include_directories(prismvr SYSTEM PRIVATE
    "${INVAR_DIR}/packages/host/native"
    "${INVAR_DIR}/packages/hostapi/native"
)

target_compile_options(prismvr PRIVATE
    -Wall
    -Wextra
    -Wno-unused-function
    -Wno-unused-parameter
)

target_link_options(prismvr PRIVATE
    -Wl,-Bsymbolic
    -Wl,--gc-sections
    -Wl,--strip-all
)

target_link_libraries(prismvr
    "${PRISM_UI_LIB}"
    "${PION_RT_ANDROID_LIB}"
    OpenXR::openxr_loader
    EGL
    GLESv3
    android
    log
    m
    z
)
