// SPDX-License-Identifier: Apache-2.0
// UtterCore: the speech and clean-up engines Utter's apps share, behind a C
// interface Swift imports directly. Speech recognition is Qwen3-ASR on MLX
// (sglang_omni_mlx/native, the code Voxt's qwen3_asr_server runs on the Mac);
// clean-up is voxt-polish's PolishEngine on llama.cpp, the engine Utter.app's
// voxt_polish_cpp serves. Neither engine is thread-safe: call each handle from
// one thread at a time.
#pragma once

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// Failing calls return NULL and write a message into err (err_size bytes,
// always NUL-terminated); err may be NULL.

typedef struct utter_asr utter_asr;

typedef struct {
  double total_ms;
  int32_t generated_tokens;
  int32_t audio_samples;
} utter_asr_stats;

// model_dir holds the Qwen3-ASR checkpoint (config.json, model.safetensors,
// vocab.json, merges.txt, ...). cache_limit_bytes caps MLX's buffer cache.
utter_asr *utter_asr_create(const char *model_dir, size_t cache_limit_bytes,
                            char *err, size_t err_size);
// samples: mono float32 at 16 kHz. language: a Qwen3-ASR language name or
// code ("Chinese", "zh"), or NULL to detect it. Returns UTF-8 text to free
// with utter_free.
char *utter_asr_transcribe(utter_asr *asr, const float *samples,
                           size_t sample_count, const char *language,
                           utter_asr_stats *stats, char *err, size_t err_size);
void utter_asr_destroy(utter_asr *asr);

typedef struct utter_polish utter_polish;

typedef struct {
  double total_ms;
  double prefill_ms;
  double decode_ms;
  int32_t prompt_tokens;
  int32_t generated_tokens;
  int32_t draft_proposed;
  int32_t draft_accepted;
  int32_t fell_back;
} utter_polish_stats;

// The configuration Utter.app runs voxt_polish_cpp with: the GGUF model, the
// system prompt file (prompts/sft_system_v7.txt), n-gram speculative decoding
// with 6 draft tokens, all layers on Metal. dict_path may be NULL.
utter_polish *utter_polish_create(const char *model_path,
                                  const char *system_prompt_path,
                                  const char *dict_path, char *err,
                                  size_t err_size);
typedef struct {
  // 0 keeps every layer on the CPU (iOS refuses GPU work from an app in the
  // background).
  int32_t gpu;
  // CPU threads; 0 for the engine's default.
  int32_t cpu_threads;
  // n-gram speculative decoding with 6 draft tokens.
  int32_t speculative;
} utter_polish_options;

utter_polish *utter_polish_create_with(const char *model_path,
                                       const char *system_prompt_path,
                                       const char *dict_path,
                                       const utter_polish_options *options,
                                       char *err, size_t err_size);
char *utter_polish_run(utter_polish *polish, const char *text,
                       utter_polish_stats *stats, char *err, size_t err_size);
void utter_polish_destroy(utter_polish *polish);

void utter_free(char *text);

// MLX's GPU memory: what arrays hold now, the peak since the last reset, and
// the buffer cache.
size_t utter_mlx_active_bytes(void);
size_t utter_mlx_peak_bytes(void);
size_t utter_mlx_cache_bytes(void);
void utter_mlx_reset_peak(void);
void utter_mlx_clear_cache(void);
// Where MLX runs what comes next (ASR): 1 the GPU (default), 0 the CPU.
void utter_mlx_use_gpu(int gpu);

#ifdef __cplusplus
}
#endif
