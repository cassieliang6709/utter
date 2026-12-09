# SPDX-License-Identifier: Apache-2.0
# UtterCore: Qwen3-ASR from sglang_omni_mlx/native (on MLX) and voxt-polish's
# PolishEngine (on llama.cpp) behind include/utter_core.h, as static libraries
# for the iPhone app (and the Mac, for utter_core_cli). scripts/build-core.sh
# configures it. Only the sources Qwen3-ASR transcription needs are compiled:
# no HTTP server, no realtime sessions, no other models.
cmake_minimum_required(VERSION 3.24)
project(utter_core LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_POSITION_INDEPENDENT_CODE ON)

set(SGLANG_OMNI_NATIVE "" CACHE PATH "sglang_omni_mlx/native")
set(VOXT_POLISH_CPP "" CACHE PATH "voxt-polish/cpp")
set(LLAMA_SOURCE_DIR "" CACHE PATH "llama.cpp at voxt-polish's pinned commit")
option(UTTER_CORE_CLI "Build utter_core_cli (Mac)" OFF)
foreach(dir SGLANG_OMNI_NATIVE VOXT_POLISH_CPP LLAMA_SOURCE_DIR)
  if(NOT IS_DIRECTORY "${${dir}}")
    message(FATAL_ERROR "Set ${dir}: scripts/build-core.sh does")
  endif()
endforeach()

find_package(MLX CONFIG REQUIRED PATHS "${MLX_DIR}" NO_DEFAULT_PATH)

# The same pins as sglang_omni_mlx/native/CMakeLists.txt.
set(CMAKE_POLICY_VERSION_MINIMUM 3.5)
include(FetchContent)
FetchContent_Declare(
  nlohmann_json
  URL https://github.com/nlohmann/json/releases/download/v3.11.3/json.tar.xz
  URL_HASH SHA256=d6c65aca6b1ed68e7a182f4757257b107ae403032760ed6ef121c9d55e81757d
  EXCLUDE_FROM_ALL)
set(PCRE2_BUILD_PCRE2GREP OFF CACHE BOOL "" FORCE)
set(PCRE2_BUILD_TESTS OFF CACHE BOOL "" FORCE)
set(PCRE2_SUPPORT_UNICODE ON CACHE BOOL "" FORCE)
set(PCRE2_SUPPORT_JIT OFF CACHE BOOL "" FORCE)
FetchContent_Declare(
  pcre2
  GIT_REPOSITORY https://github.com/PCRE2Project/pcre2.git
  GIT_TAG 6ae58beca071f13ccfed31d03b3f479ab520639b # pcre2-10.44
  EXCLUDE_FROM_ALL)
set(YAML_CPP_BUILD_CONTRIB OFF CACHE BOOL "" FORCE)
set(YAML_CPP_BUILD_TOOLS OFF CACHE BOOL "" FORCE)
set(YAML_CPP_BUILD_TESTS OFF CACHE BOOL "" FORCE)
set(YAML_CPP_FORMAT_SOURCE OFF CACHE BOOL "" FORCE)
set(YAML_CPP_INSTALL OFF CACHE BOOL "" FORCE)
set(YAML_BUILD_SHARED_LIBS OFF CACHE BOOL "" FORCE)
FetchContent_Declare(
  yaml_cpp
  GIT_REPOSITORY https://github.com/jbeder/yaml-cpp.git
  GIT_TAG f7320141120f720aecc4c32be25586e7da9eb978 # 0.8.0
  EXCLUDE_FROM_ALL)
set(BUILD_SHARED_LIBS OFF)
FetchContent_MakeAvailable(nlohmann_json pcre2 yaml_cpp)

set(native_src "${SGLANG_OMNI_NATIVE}/src")
add_library(utter_qwen3_asr STATIC
  ${native_src}/common/audio.cpp
  ${native_src}/common/audio_chunks.cpp
  ${native_src}/common/dflash_draft.cpp
  ${native_src}/common/kv_cache.cpp
  ${native_src}/common/layers.cpp
  ${native_src}/common/qwen3_decoder.cpp
  ${native_src}/common/text.cpp
  ${native_src}/common/tokenizer.cpp
  ${native_src}/common/transcription.cpp
  ${native_src}/common/worker.cpp
  ${native_src}/qwen3_asr/qwen3_audio.cpp
  ${native_src}/qwen3_asr/qwen3_asr_model.cpp
  ${native_src}/qwen3_asr/qwen3_asr_transcriber.cpp)
target_include_directories(utter_qwen3_asr PUBLIC ${native_src})
target_link_libraries(utter_qwen3_asr PUBLIC mlx nlohmann_json::nlohmann_json
  pcre2-8-static "-framework CoreFoundation" PRIVATE yaml-cpp::yaml-cpp)
target_compile_options(utter_qwen3_asr PUBLIC ${MLX_CXX_FLAGS})
# The rounding notes of sglang_omni_mlx/native/CMakeLists.txt.
set_source_files_properties(${native_src}/common/audio_chunks.cpp
  PROPERTIES COMPILE_OPTIONS -ffp-contract=off)

# llama.cpp as voxt-polish/cpp/CMakeLists.txt builds it in: static, Metal with
# its shaders embedded. On iOS the shaders are compiled here into
# default.metallib, which the app bundles: compiling the embedded source on
# the phone at launch fails on the iPhone SE 3 (the Metal compiler service
# drops the connection) and llama.cpp then crashes.
set(GGML_METAL ON CACHE BOOL "" FORCE)
if(CMAKE_SYSTEM_NAME STREQUAL "iOS")
  set(GGML_METAL_EMBED_LIBRARY OFF CACHE BOOL "" FORCE)
  set(GGML_METAL_TARGET_OS "ios" CACHE STRING "" FORCE)
else()
  set(GGML_METAL_EMBED_LIBRARY ON CACHE BOOL "" FORCE)
endif()
set(GGML_NATIVE OFF CACHE BOOL "" FORCE)
set(GGML_OPENMP OFF CACHE BOOL "" FORCE)
set(LLAMA_CURL OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_COMMON OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_TESTS OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_EXAMPLES OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_SERVER OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_TOOLS OFF CACHE BOOL "" FORCE)
add_subdirectory("${LLAMA_SOURCE_DIR}" llama.cpp EXCLUDE_FROM_ALL)

add_library(utter_polish STATIC
  ${VOXT_POLISH_CPP}/polish_engine.cpp
  ${VOXT_POLISH_CPP}/number_harness.cpp)
target_include_directories(utter_polish PUBLIC ${VOXT_POLISH_CPP})
target_link_libraries(utter_polish PUBLIC llama)
target_compile_options(utter_polish PRIVATE -O3 -Wno-unused-parameter)

add_library(utter_core STATIC src/utter_core.cpp)
target_include_directories(utter_core PUBLIC include)
target_link_libraries(utter_core PUBLIC utter_qwen3_asr utter_polish)
target_compile_options(utter_core PRIVATE -Wall -Wextra)
if(TARGET ggml-metal-lib)
  # llama.cpp is EXCLUDE_FROM_ALL, so its ALL target needs pulling in.
  add_dependencies(utter_core ggml-metal-lib)
endif()

if(UTTER_CORE_CLI)
  add_executable(utter_core_cli tools/utter_core_cli.cpp)
  target_link_libraries(utter_core_cli PRIVATE utter_core)
endif()
