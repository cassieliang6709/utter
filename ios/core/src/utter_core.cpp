// SPDX-License-Identifier: Apache-2.0
#include "utter_core.h"

#include <atomic>
#include <chrono>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <memory>
#include <sstream>
#include <string>
#include <vector>

#include "mlx/compile.h"
#include "mlx/device.h"
#include "mlx/memory.h"
#include "polish_engine.hpp"
#include "qwen3_asr/qwen3_asr_transcriber.h"

struct utter_asr {
  std::unique_ptr<qwen3_asr::Qwen3ASRTranscriber> transcriber;
};

struct utter_polish {
  std::unique_ptr<voxt::PolishEngine> engine;
};

namespace {

void SetError(char *err, size_t err_size, const std::string &message) {
  if (err == nullptr || err_size == 0) return;
  std::strncpy(err, message.c_str(), err_size - 1);
  err[err_size - 1] = '\0';
}

char *CopyString(const std::string &s) {
  char *out = static_cast<char *>(std::malloc(s.size() + 1));
  if (out != nullptr) std::memcpy(out, s.c_str(), s.size() + 1);
  return out;
}

// As voxt_polish_cpp's main.cpp reads --system-prompt: trailing newlines off.
std::string ReadPrompt(const std::string &path) {
  std::ifstream in(path);
  if (!in) throw std::runtime_error("cannot open " + path);
  std::ostringstream ss;
  ss << in.rdbuf();
  std::string s = ss.str();
  while (!s.empty() && (s.back() == '\n' || s.back() == '\r')) s.pop_back();
  return s;
}

double MillisecondsSince(std::chrono::steady_clock::time_point start) {
  return std::chrono::duration<double, std::milli>(
             std::chrono::steady_clock::now() - start)
      .count();
}

} // namespace

extern "C" {

utter_asr *utter_asr_create(const char *model_dir, size_t cache_limit_bytes,
                            char *err, size_t err_size) {
  try {
    auto asr = std::make_unique<utter_asr>();
    // No DFlash draft: the iPhone first runs the plain greedy decoder.
    asr->transcriber = std::make_unique<qwen3_asr::Qwen3ASRTranscriber>(
        model_dir, omni_common::DraftOptions{},
        omni_common::DraftPolicy::kAdaptive);
    mlx::core::set_cache_limit(cache_limit_bytes);
    return asr.release();
  } catch (const std::exception &e) {
    SetError(err, err_size, e.what());
    return nullptr;
  }
}

char *utter_asr_transcribe(utter_asr *asr, const float *samples,
                           size_t sample_count, const char *language,
                           utter_asr_stats *stats, char *err, size_t err_size) {
  try {
    const auto start = std::chrono::steady_clock::now();
    std::vector<float> audio(samples, samples + sample_count);
    qwen3_asr::TranscriptionOptions options;
    if (language != nullptr && *language != '\0') {
      options.language = qwen3_asr::NormalizeLanguage(language);
    }
    // What qwen3_asr_server sets when a request leaves it out.
    options.stop_on_token_loop = true;
    std::atomic<bool> cancel{false};
    const auto result = asr->transcriber->Transcribe(audio, options, cancel);
    if (stats != nullptr) {
      stats->total_ms = MillisecondsSince(start);
      stats->generated_tokens = result.generated_token_count;
      stats->audio_samples = static_cast<int32_t>(sample_count);
    }
    return CopyString(result.text);
  } catch (const std::exception &e) {
    SetError(err, err_size, e.what());
    return nullptr;
  }
}

void utter_asr_destroy(utter_asr *asr) { delete asr; }

utter_polish *utter_polish_create(const char *model_path,
                                  const char *system_prompt_path,
                                  const char *dict_path, char *err,
                                  size_t err_size) {
  const utter_polish_options options = {1, 0, 1};
  return utter_polish_create_with(model_path, system_prompt_path, dict_path,
                                  &options, err, err_size);
}

utter_polish *utter_polish_create_with(const char *model_path,
                                       const char *system_prompt_path,
                                       const char *dict_path,
                                       const utter_polish_options *options,
                                       char *err, size_t err_size) {
  try {
    voxt::EngineConfig cfg;
    if (!options->gpu) cfg.n_gpu_layers = 0;
    if (options->cpu_threads > 0) {
      cfg.n_threads = options->cpu_threads;
      cfg.n_threads_batch = options->cpu_threads;
    }
    cfg.model_path = model_path;
    cfg.system_prompt = ReadPrompt(system_prompt_path);
    if (dict_path != nullptr) cfg.dict_path = dict_path;
    cfg.enable_spec = options->speculative != 0;
    cfg.draft_max = 6;
    auto polish = std::make_unique<utter_polish>();
    polish->engine = std::make_unique<voxt::PolishEngine>(cfg);
    return polish.release();
  } catch (const std::exception &e) {
    SetError(err, err_size, e.what());
    return nullptr;
  }
}

char *utter_polish_run(utter_polish *polish, const char *text,
                       utter_polish_stats *stats, char *err, size_t err_size) {
  try {
    const auto m = polish->engine->polish(text);
    if (stats != nullptr) {
      stats->total_ms = m.total_ms;
      stats->prefill_ms = m.prefill_ms;
      stats->decode_ms = m.decode_ms;
      stats->prompt_tokens = m.prompt_tokens;
      stats->generated_tokens = m.generated_tokens;
      stats->draft_proposed = m.draft_proposed;
      stats->draft_accepted = m.draft_accepted;
      stats->fell_back = m.fell_back ? 1 : 0;
    }
    return CopyString(m.output);
  } catch (const std::exception &e) {
    SetError(err, err_size, e.what());
    return nullptr;
  }
}

void utter_polish_destroy(utter_polish *polish) { delete polish; }

void utter_free(char *text) { std::free(text); }

size_t utter_mlx_active_bytes(void) { return mlx::core::get_active_memory(); }
size_t utter_mlx_peak_bytes(void) { return mlx::core::get_peak_memory(); }
size_t utter_mlx_cache_bytes(void) { return mlx::core::get_cache_memory(); }
void utter_mlx_reset_peak(void) { mlx::core::reset_peak_memory(); }
void utter_mlx_clear_cache(void) { mlx::core::clear_cache(); }
void utter_mlx_use_gpu(int gpu) {
  mlx::core::set_default_device(gpu ? mlx::core::Device::gpu
                                    : mlx::core::Device::cpu);
  // MLX cannot compile graphs for the CPU on iOS ("CPU compilation not
  // supported on the platform"), so mx::compile runs them uncompiled there.
  if (gpu) {
    mlx::core::enable_compile();
  } else {
    mlx::core::disable_compile();
  }
}

} // extern "C"
