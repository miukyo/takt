#include <aaudio/AAudio.h>
#include <android/api-level.h>
#include <dlfcn.h>
#include <jni.h>

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <cstring>
#include <memory>
#include <mutex>
#include <sstream>
#include <stdexcept>
#include <string>
#include <unordered_map>
#include <vector>

namespace {

constexpr aaudio_format_t kFormatI16 = AAUDIO_FORMAT_PCM_I16;       // 1
constexpr aaudio_format_t kFormatFloat = AAUDIO_FORMAT_PCM_FLOAT;   // 2
constexpr aaudio_format_t kFormatI24Packed = static_cast<aaudio_format_t>(3);
constexpr aaudio_format_t kFormatI32 = static_cast<aaudio_format_t>(4);

// Optional API 28+ builder setters resolved at runtime so minSdk 26 links cleanly.
using SetUsageFn = void (*)(AAudioStreamBuilder *, int32_t);
using SetContentTypeFn = void (*)(AAudioStreamBuilder *, int32_t);

constexpr int32_t kUsageMedia = 1;
constexpr int32_t kContentTypeMusic = 2;
constexpr int64_t kWaitTimeoutNs = 1500000000LL; // 1.5s

const char *formatName(aaudio_format_t fmt) {
    switch (fmt) {
        case kFormatI16:
            return "PCM_I16";
        case kFormatFloat:
            return "PCM_FLOAT";
        case kFormatI24Packed:
            return "PCM_I24_PACKED";
        case kFormatI32:
            return "PCM_I32";
        default:
            return "UNKNOWN";
    }
}

int bytesPerSample(aaudio_format_t fmt) {
    switch (fmt) {
        case kFormatI16:
            return 2;
        case kFormatI24Packed:
            return 3;
        case kFormatFloat:
        case kFormatI32:
            return 4;
        default:
            return 0;
    }
}

void throwIllegalState(JNIEnv *env, const std::string &msg) {
    jclass cls = env->FindClass("java/lang/IllegalStateException");
    if (cls != nullptr) {
        env->ThrowNew(cls, msg.c_str());
    }
}

class ExclusiveStream {
    AAudioStream *stream_ = nullptr;
    aaudio_format_t format_ = AAUDIO_FORMAT_INVALID;
    int32_t sampleRate_ = 0;
    int32_t channels_ = 0;
    int32_t deviceId_ = 0;
    int32_t frameBytes_ = 0;

    // Single-producer (write), single-consumer (audio data callback) ring buffer.
    std::vector<uint8_t> ring_;
    std::atomic<uint64_t> read_{0};
    std::atomic<uint64_t> written_{0};
    std::atomic<uint64_t> musicFrames_{0};
    std::atomic<int64_t> lastMusicEnd_{0};
    std::atomic<int64_t> callbackFrames_{0};
    int64_t frameBase_ = 0;

    std::atomic<bool> disconnected_{false};
    std::atomic<bool> paused_{true};
    std::atomic<bool> flushing_{false};
    std::atomic<bool> closing_{false};

    std::mutex opMutex_;
    std::mutex waitMutex_;
    std::condition_variable waitCv_;
    int activeWrites_ = 0;

    static aaudio_data_callback_result_t onDataCallback(
        AAudioStream * /*stream*/,
        void *userData,
        void *audioData,
        int32_t numFrames
    ) {
        return static_cast<ExclusiveStream *>(userData)->fillAudio(
            static_cast<uint8_t *>(audioData), numFrames
        );
    }

    static void onErrorCallback(
        AAudioStream * /*stream*/,
        void *userData,
        aaudio_result_t error
    ) {
        auto *self = static_cast<ExclusiveStream *>(userData);
        if (error == AAUDIO_ERROR_DISCONNECTED) {
            self->disconnected_.store(true, std::memory_order_release);
            self->waitCv_.notify_all();
        }
    }

    aaudio_data_callback_result_t fillAudio(uint8_t *out, int32_t numFrames) {
        if (numFrames <= 0 || ring_.empty()) {
            return AAUDIO_CALLBACK_RESULT_CONTINUE;
        }
        const size_t ringSize = ring_.size();
        const size_t requested = static_cast<size_t>(numFrames) * frameBytes_;
        const uint64_t r = read_.load(std::memory_order_relaxed);
        const uint64_t w = written_.load(std::memory_order_acquire);
        const size_t avail = static_cast<size_t>(std::min<uint64_t>(requested, w - r));
        if (avail > 0) {
            const size_t start = static_cast<size_t>(r % ringSize);
            const size_t first = std::min(avail, ringSize - start);
            std::memcpy(out, ring_.data() + start, first);
            if (avail > first) {
                std::memcpy(out + first, ring_.data(), avail - first);
            }
            read_.store(r + avail, std::memory_order_release);
            const int64_t framesRead = static_cast<int64_t>(avail / frameBytes_);
            musicFrames_.fetch_add(static_cast<uint64_t>(framesRead), std::memory_order_relaxed);
            const int64_t cbFrames = callbackFrames_.load(std::memory_order_relaxed);
            lastMusicEnd_.store(frameBase_ + cbFrames + framesRead, std::memory_order_release);
        }
        if (avail < requested) {
            std::memset(out + avail, 0, requested - avail);
        }
        callbackFrames_.fetch_add(numFrames, std::memory_order_relaxed);
        if (avail > 0) {
            waitCv_.notify_all();
        }
        return AAUDIO_CALLBACK_RESULT_CONTINUE;
    }

    bool waitForState(aaudio_stream_state_t target, int64_t timeoutNs) {
        if (!stream_) return false;
        aaudio_stream_state_t cur = AAudioStream_getState(stream_);
        if (cur == target) return true;
        aaudio_stream_state_t next = cur;
        const aaudio_result_t res =
            AAudioStream_waitForStateChange(stream_, cur, &next, timeoutNs);
        return res == AAUDIO_OK && next == target;
    }

    void waitWritesDrain() {
        std::unique_lock<std::mutex> lk(waitMutex_);
        waitCv_.wait(lk, [this] { return activeWrites_ == 0; });
    }

public:
    ExclusiveStream(int32_t sampleRate, int32_t channels, int32_t sourceBits, int32_t deviceId)
        : sampleRate_(sampleRate), channels_(channels) {
        const int api = android_get_device_api_level();
        if (api < 27) {
            throw std::runtime_error("AAudio exclusive requires Android 8.1+ (API 27)");
        }
        if (sampleRate < 8000 || sampleRate > 768000 || channels < 1 || channels > 2) {
            throw std::runtime_error("Unsupported stream parameters for AAudio exclusive");
        }
        if (sourceBits != 16 && sourceBits != 24 && sourceBits != 32) {
            throw std::runtime_error("Unsupported bit depth for AAudio exclusive");
        }

        std::vector<aaudio_format_t> candidates;
        if (sourceBits <= 16) {
            candidates.push_back(kFormatI16);
        }
        if (sourceBits <= 24 && api >= 31) {
            candidates.push_back(kFormatI24Packed);
        }
        if (api >= 31) {
            candidates.push_back(kFormatI32);
        }
        if (sourceBits <= 24) {
            candidates.push_back(kFormatFloat);
        }

        auto setUsage = reinterpret_cast<SetUsageFn>(
            dlsym(RTLD_DEFAULT, "AAudioStreamBuilder_setUsage")
        );
        auto setContentType = reinterpret_cast<SetContentTypeFn>(
            dlsym(RTLD_DEFAULT, "AAudioStreamBuilder_setContentType")
        );

        std::ostringstream log;
        log << "req=" << sampleRate << "Hz/" << channels << "ch/" << sourceBits
            << "b/dev=" << deviceId;

        for (aaudio_format_t fmt : candidates) {
            AAudioStreamBuilder *builder = nullptr;
            if (AAudio_createStreamBuilder(&builder) != AAUDIO_OK || !builder) {
                log << "; createBuilder failed";
                continue;
            }
            AAudioStreamBuilder_setDirection(builder, AAUDIO_DIRECTION_OUTPUT);
            AAudioStreamBuilder_setSharingMode(builder, AAUDIO_SHARING_MODE_EXCLUSIVE);
            AAudioStreamBuilder_setPerformanceMode(builder, AAUDIO_PERFORMANCE_MODE_LOW_LATENCY);
            AAudioStreamBuilder_setSampleRate(builder, sampleRate);
            AAudioStreamBuilder_setChannelCount(builder, channels);
            AAudioStreamBuilder_setFormat(builder, fmt);
            if (deviceId > 0) {
                AAudioStreamBuilder_setDeviceId(builder, deviceId);
            }
            if (setUsage) {
                setUsage(builder, kUsageMedia);
            }
            if (setContentType) {
                setContentType(builder, kContentTypeMusic);
            }
            AAudioStreamBuilder_setDataCallback(builder, onDataCallback, this);
            AAudioStreamBuilder_setErrorCallback(builder, onErrorCallback, this);

            AAudioStream *opened = nullptr;
            const aaudio_result_t openRes = AAudioStreamBuilder_openStream(builder, &opened);
            AAudioStreamBuilder_delete(builder);

            log << "; " << formatName(fmt);
            if (openRes != AAUDIO_OK || !opened) {
                log << "=openErr(" << AAudio_convertResultToText(openRes) << ")";
                continue;
            }

            const aaudio_sharing_mode_t actualSharing = AAudioStream_getSharingMode(opened);
            const int32_t actualRate = AAudioStream_getSampleRate(opened);
            const int32_t actualChannels = AAudioStream_getChannelCount(opened);
            const aaudio_format_t actualFmt = AAudioStream_getFormat(opened);
            const int32_t actualDev = AAudioStream_getDeviceId(opened);

            const bool exact =
                actualSharing == AAUDIO_SHARING_MODE_EXCLUSIVE &&
                actualRate == sampleRate &&
                actualChannels == channels &&
                actualFmt == fmt &&
                (deviceId == 0 || actualDev == deviceId);

            if (exact) {
                stream_ = opened;
                format_ = actualFmt;
                deviceId_ = actualDev;
                frameBytes_ = channels * bytesPerSample(actualFmt);
                // ~250 ms ring buffer aligned to whole frames.
                const size_t capFrames = static_cast<size_t>(std::max<int32_t>(sampleRate / 4, 2048));
                ring_.resize(capFrames * frameBytes_, 0);
                frameBase_ = AAudioStream_getFramesWritten(stream_);
                lastMusicEnd_.store(frameBase_, std::memory_order_release);
                return;
            }

            log << "=actual(share=" << actualSharing
                << ",rate=" << actualRate
                << ",ch=" << actualChannels
                << ",fmt=" << actualFmt
                << ",dev=" << actualDev << ")";
            AAudioStream_close(opened);
        }

        throw std::runtime_error("AAudio exclusive unavailable: " + log.str());
    }

    ~ExclusiveStream() {
        close();
    }

    int32_t formatCode() const { return static_cast<int32_t>(format_); }
    int32_t deviceId() const { return deviceId_; }

    // Returns bytes written, 0 if interrupted by pause/flush/stop, or -2 if disconnected.
    int32_t write(const uint8_t *data, int32_t byteCount) {
        if (!data || byteCount <= 0 || frameBytes_ <= 0) {
            return 0;
        }
        const int32_t aligned = (byteCount / frameBytes_) * frameBytes_;
        if (aligned <= 0) {
            return 0;
        }

        {
            std::lock_guard<std::mutex> lk(waitMutex_);
            if (closing_.load(std::memory_order_acquire) ||
                flushing_.load(std::memory_order_acquire)) {
                return 0;
            }
            if (disconnected_.load(std::memory_order_acquire)) {
                return -2;
            }
            activeWrites_++;
        }

        auto finishWrite = [this]() {
            std::lock_guard<std::mutex> lk(waitMutex_);
            activeWrites_--;
            if (activeWrites_ == 0) {
                waitCv_.notify_all();
            }
        };

        int32_t totalWritten = 0;
        const size_t ringSize = ring_.size();
        while (totalWritten < aligned) {
            if (disconnected_.load(std::memory_order_acquire)) {
                finishWrite();
                return -2;
            }
            if (closing_.load(std::memory_order_acquire) ||
                flushing_.load(std::memory_order_acquire) ||
                paused_.load(std::memory_order_acquire)) {
                break;
            }

            const uint64_t w = written_.load(std::memory_order_relaxed);
            const uint64_t r = read_.load(std::memory_order_acquire);
            const size_t freeBytes = ringSize - static_cast<size_t>(w - r);
            const size_t remaining = static_cast<size_t>(aligned - totalWritten);
            const size_t chunk = (std::min(freeBytes, remaining) / frameBytes_) * frameBytes_;

            if (chunk > 0) {
                const size_t start = static_cast<size_t>(w % ringSize);
                const size_t first = std::min(chunk, ringSize - start);
                std::memcpy(ring_.data() + start, data + totalWritten, first);
                if (chunk > first) {
                    std::memcpy(ring_.data(), data + totalWritten + first, chunk - first);
                }
                written_.store(w + chunk, std::memory_order_release);
                totalWritten += static_cast<int32_t>(chunk);
                continue;
            }

            std::unique_lock<std::mutex> lk(waitMutex_);
            waitCv_.wait_for(lk, std::chrono::milliseconds(15), [this, ringSize, w] {
                if (closing_.load(std::memory_order_acquire) ||
                    flushing_.load(std::memory_order_acquire) ||
                    paused_.load(std::memory_order_acquire) ||
                    disconnected_.load(std::memory_order_acquire)) {
                    return true;
                }
                const uint64_t rNow = read_.load(std::memory_order_acquire);
                return (ringSize - static_cast<size_t>(w - rNow)) >= static_cast<size_t>(frameBytes_);
            });
        }

        finishWrite();
        if (totalWritten == 0 && disconnected_.load(std::memory_order_acquire)) {
            return -2;
        }
        return totalWritten;
    }

    void start() {
        std::lock_guard<std::mutex> lk(opMutex_);
        if (!stream_ || closing_.load(std::memory_order_acquire)) return;
        if (disconnected_.load(std::memory_order_acquire)) {
            throw std::runtime_error("AAudio disconnected");
        }
        paused_.store(false, std::memory_order_release);
        const aaudio_stream_state_t state = AAudioStream_getState(stream_);
        if (state == AAUDIO_STREAM_STATE_STARTED || state == AAUDIO_STREAM_STATE_STARTING) {
            return;
        }
        const aaudio_result_t res = AAudioStream_requestStart(stream_);
        if (res != AAUDIO_OK) {
            paused_.store(true, std::memory_order_release);
            throw std::runtime_error(std::string("AAudio start failed: ") + AAudio_convertResultToText(res));
        }
    }

    void pause() {
        std::lock_guard<std::mutex> lk(opMutex_);
        if (!stream_ || closing_.load(std::memory_order_acquire)) return;
        paused_.store(true, std::memory_order_release);
        waitCv_.notify_all();
        const aaudio_stream_state_t state = AAudioStream_getState(stream_);
        if (state == AAUDIO_STREAM_STATE_STARTED || state == AAUDIO_STREAM_STATE_STARTING) {
            AAudioStream_requestPause(stream_);
            waitForState(AAUDIO_STREAM_STATE_PAUSED, kWaitTimeoutNs);
        }
    }

    void flush() {
        std::lock_guard<std::mutex> lk(opMutex_);
        if (!stream_ || closing_.load(std::memory_order_acquire)) return;
        flushing_.store(true, std::memory_order_release);
        waitCv_.notify_all();
        waitWritesDrain();

        if (!disconnected_.load(std::memory_order_acquire)) {
            const aaudio_stream_state_t state = AAudioStream_getState(stream_);
            if (state == AAUDIO_STREAM_STATE_STARTED || state == AAUDIO_STREAM_STATE_STARTING) {
                AAudioStream_requestPause(stream_);
                waitForState(AAUDIO_STREAM_STATE_PAUSED, kWaitTimeoutNs);
            }
            const aaudio_stream_state_t afterPause = AAudioStream_getState(stream_);
            if (afterPause == AAUDIO_STREAM_STATE_PAUSED ||
                afterPause == AAUDIO_STREAM_STATE_STOPPED) {
                AAudioStream_requestFlush(stream_);
                waitForState(AAUDIO_STREAM_STATE_FLUSHED, kWaitTimeoutNs);
            }
        }
        read_.store(0, std::memory_order_release);
        written_.store(0, std::memory_order_release);
        musicFrames_.store(0, std::memory_order_release);
        callbackFrames_.store(0, std::memory_order_release);
        frameBase_ = stream_ ? AAudioStream_getFramesWritten(stream_) : 0;
        lastMusicEnd_.store(frameBase_, std::memory_order_release);
        flushing_.store(false, std::memory_order_release);
    }

    void stop() {
        std::lock_guard<std::mutex> lk(opMutex_);
        if (!stream_ || closing_.load(std::memory_order_acquire)) return;
        paused_.store(true, std::memory_order_release);
        flushing_.store(true, std::memory_order_release);
        waitCv_.notify_all();
        waitWritesDrain();
        if (!disconnected_.load(std::memory_order_acquire)) {
            AAudioStream_requestStop(stream_);
            waitForState(AAUDIO_STREAM_STATE_STOPPED, kWaitTimeoutNs);
        }
        flushing_.store(false, std::memory_order_release);
    }

    void close() {
        std::lock_guard<std::mutex> lk(opMutex_);
        if (closing_.exchange(true, std::memory_order_acq_rel)) {
            return;
        }
        paused_.store(true, std::memory_order_release);
        waitCv_.notify_all();
        waitWritesDrain();
        if (stream_) {
            AAudioStream_requestStop(stream_);
            AAudioStream_close(stream_);
            stream_ = nullptr;
        }
    }

    int64_t playedFrames() {
        if (!stream_ || closing_.load(std::memory_order_acquire)) return 0;
        const int64_t music = static_cast<int64_t>(musicFrames_.load(std::memory_order_acquire));
        int64_t presented = 0;
        int64_t nanos = 0;
        if (AAudioStream_getTimestamp(stream_, CLOCK_MONOTONIC, &presented, &nanos) == AAUDIO_OK) {
            const int64_t end = lastMusicEnd_.load(std::memory_order_acquire);
            const int64_t pending = std::max<int64_t>(0, end - presented);
            return std::max<int64_t>(0, music - pending);
        }
        return music;
    }
};

std::mutex gHandlesMutex;
std::unordered_map<jlong, std::shared_ptr<ExclusiveStream>> gHandles;
jlong gNextHandle = 1;

std::shared_ptr<ExclusiveStream> lookupHandle(jlong handle) {
    std::lock_guard<std::mutex> lk(gHandlesMutex);
    auto it = gHandles.find(handle);
    if (it == gHandles.end()) return nullptr;
    return it->second;
}

} // namespace

extern "C" {

JNIEXPORT jlong JNICALL
Java_takt_modules_androidaudio_AAudioExclusiveBridge_nativeOpen(
    JNIEnv *env,
    jobject /*thiz*/,
    jint sampleRate,
    jint channels,
    jint sourceBits,
    jint deviceId,
    jintArray outMeta
) {
    try {
        auto s = std::make_shared<ExclusiveStream>(sampleRate, channels, sourceBits, deviceId);
        if (outMeta != nullptr && env->GetArrayLength(outMeta) >= 2) {
            jint meta[2] = {s->formatCode(), s->deviceId()};
            env->SetIntArrayRegion(outMeta, 0, 2, meta);
        }
        std::lock_guard<std::mutex> lk(gHandlesMutex);
        const jlong id = gNextHandle++;
        gHandles.emplace(id, std::move(s));
        return id;
    } catch (const std::exception &e) {
        throwIllegalState(env, e.what());
        return 0;
    }
}

JNIEXPORT jint JNICALL
Java_takt_modules_androidaudio_AAudioExclusiveBridge_nativeWrite(
    JNIEnv * /*env*/,
    jobject /*thiz*/,
    jlong handle,
    jlong directAddr,
    jint byteCount
) {
    auto s = lookupHandle(handle);
    if (!s) return -2;
    return s->write(reinterpret_cast<const uint8_t *>(static_cast<uintptr_t>(directAddr)), byteCount);
}

JNIEXPORT void JNICALL
Java_takt_modules_androidaudio_AAudioExclusiveBridge_nativeStart(
    JNIEnv *env,
    jobject /*thiz*/,
    jlong handle
) {
    auto s = lookupHandle(handle);
    if (!s) return;
    try {
        s->start();
    } catch (const std::exception &e) {
        throwIllegalState(env, e.what());
    }
}

JNIEXPORT void JNICALL
Java_takt_modules_androidaudio_AAudioExclusiveBridge_nativePause(
    JNIEnv * /*env*/,
    jobject /*thiz*/,
    jlong handle
) {
    if (auto s = lookupHandle(handle)) s->pause();
}

JNIEXPORT void JNICALL
Java_takt_modules_androidaudio_AAudioExclusiveBridge_nativeFlush(
    JNIEnv * /*env*/,
    jobject /*thiz*/,
    jlong handle
) {
    if (auto s = lookupHandle(handle)) s->flush();
}

JNIEXPORT void JNICALL
Java_takt_modules_androidaudio_AAudioExclusiveBridge_nativeStop(
    JNIEnv * /*env*/,
    jobject /*thiz*/,
    jlong handle
) {
    if (auto s = lookupHandle(handle)) s->stop();
}

JNIEXPORT void JNICALL
Java_takt_modules_androidaudio_AAudioExclusiveBridge_nativeClose(
    JNIEnv * /*env*/,
    jobject /*thiz*/,
    jlong handle
) {
    std::shared_ptr<ExclusiveStream> s;
    {
        std::lock_guard<std::mutex> lk(gHandlesMutex);
        auto it = gHandles.find(handle);
        if (it != gHandles.end()) {
            s = std::move(it->second);
            gHandles.erase(it);
        }
    }
    if (s) s->close();
}

JNIEXPORT jlong JNICALL
Java_takt_modules_androidaudio_AAudioExclusiveBridge_nativePlayedFrames(
    JNIEnv * /*env*/,
    jobject /*thiz*/,
    jlong handle
) {
    auto s = lookupHandle(handle);
    return s ? s->playedFrames() : 0;
}

} // extern "C"
