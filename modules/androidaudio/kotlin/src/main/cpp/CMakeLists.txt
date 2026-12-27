cmake_minimum_required(VERSION 3.22)
project(takt_aaudio CXX)

add_library(takt_aaudio SHARED aaudio_exclusive.cpp)
set_target_properties(takt_aaudio PROPERTIES
    CXX_STANDARD 17
    CXX_STANDARD_REQUIRED ON
    CXX_VISIBILITY_PRESET hidden)
target_link_libraries(takt_aaudio PRIVATE aaudio log)
# Linked for 16 KB pages, required on Android 15+ devices.
target_link_options(takt_aaudio PRIVATE "-Wl,-z,max-page-size=16384")
