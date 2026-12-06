// SPDX-License-Identifier: Apache-2.0
// Runs a WAV through UtterCore's ASR then clean-up on the Mac, through the
// same C interface the iPhone app calls, and prints timings and memory.
//
//   utter_core_cli --asr DIR --polish GGUF --prompt TXT --wav FILE
//                  [--language Chinese] [--repeat 3]
#include <mach/mach.h>

#include <cstdio>
#include <cstring>
#include <fstream>
#include <sstream>
#include <string>
#include <vector>

#include "common/audio.h"
#include "utter_core.h"

namespace {

double FootprintMB() {
  task_vm_info_data_t info;
  mach_msg_type_number_t count = TASK_VM_INFO_COUNT;
  if (task_info(mach_task_self(), TASK_VM_INFO,
                reinterpret_cast<task_info_t>(&info), &count) != KERN_SUCCESS) {
    return -1;
  }
  return info.phys_footprint / 1048576.0;
}

double MB(size_t bytes) { return bytes / 1048576.0; }

} // namespace

int main(int argc, char **argv) {
  std::string asr_dir, gguf, prompt, wav, language;
  int repeat = 3;
  for (int i = 1; i + 1 < argc; i += 2) {
    const std::string a = argv[i];
    if (a == "--asr") asr_dir = argv[i + 1];
    else if (a == "--polish") gguf = argv[i + 1];
    else if (a == "--prompt") prompt = argv[i + 1];
    else if (a == "--wav") wav = argv[i + 1];
    else if (a == "--language") language = argv[i + 1];
    else if (a == "--repeat") repeat = std::stoi(argv[i + 1]);
  }
  if (asr_dir.empty() || wav.empty()) {
    std::fprintf(stderr, "usage: %s --asr DIR [--polish GGUF --prompt TXT] --wav FILE "
                 "[--language Chinese] [--repeat 3]\n", argv[0]);
    return 2;
  }
  std::ifstream in(wav, std::ios::binary);
  std::stringstream ss;
  ss << in.rdbuf();
  const std::vector<float> samples = omni_common::DecodeWav(ss.str());
  char err[512] = {0};

  std::printf("{\"stage\":\"start\",\"footprint_mb\":%.1f}\n", FootprintMB());
  utter_asr *asr = utter_asr_create(asr_dir.c_str(), 256u << 20, err, sizeof err);
  if (asr == nullptr) { std::fprintf(stderr, "asr: %s\n", err); return 1; }
  std::printf("{\"stage\":\"asr_loaded\",\"footprint_mb\":%.1f,\"mlx_active_mb\":%.1f}\n",
              FootprintMB(), MB(utter_mlx_active_bytes()));
  utter_polish *polish = nullptr;
  if (!gguf.empty()) {
    polish = utter_polish_create(gguf.c_str(), prompt.c_str(), nullptr, err, sizeof err);
    if (polish == nullptr) { std::fprintf(stderr, "polish: %s\n", err); return 1; }
    std::printf("{\"stage\":\"polish_loaded\",\"footprint_mb\":%.1f}\n", FootprintMB());
  }
  for (int r = 0; r < repeat; ++r) {
    utter_asr_stats as{};
    char *text = utter_asr_transcribe(asr, samples.data(), samples.size(),
                                      language.empty() ? nullptr : language.c_str(),
                                      &as, err, sizeof err);
    if (text == nullptr) { std::fprintf(stderr, "transcribe: %s\n", err); return 1; }
    std::printf("{\"run\":%d,\"audio_s\":%.2f,\"asr_ms\":%.1f,\"asr_tokens\":%d,\"asr\":\"%s\"}\n",
                r, samples.size() / 16000.0, as.total_ms, as.generated_tokens, text);
    if (polish != nullptr) {
      utter_polish_stats ps{};
      char *out = utter_polish_run(polish, text, &ps, err, sizeof err);
      if (out == nullptr) { std::fprintf(stderr, "polish: %s\n", err); return 1; }
      std::printf("{\"run\":%d,\"polish_ms\":%.1f,\"prefill_ms\":%.1f,\"decode_ms\":%.1f,"
                  "\"gen\":%d,\"draft\":\"%d/%d\",\"fell_back\":%d,\"polished\":\"%s\"}\n",
                  r, ps.total_ms, ps.prefill_ms, ps.decode_ms, ps.generated_tokens,
                  ps.draft_accepted, ps.draft_proposed, ps.fell_back, out);
      utter_free(out);
    }
    utter_free(text);
  }
  std::printf("{\"stage\":\"done\",\"footprint_mb\":%.1f,\"mlx_peak_mb\":%.1f}\n",
              FootprintMB(), MB(utter_mlx_peak_bytes()));
  utter_polish_destroy(polish);
  utter_asr_destroy(asr);
  return 0;
}
