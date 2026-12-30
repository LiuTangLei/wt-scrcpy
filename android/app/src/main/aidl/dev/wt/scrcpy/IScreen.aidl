package dev.wt.scrcpy;

import android.os.ParcelFileDescriptor;

// The Shizuku service has no network interface and no shell command API.
interface IScreen {
    void destroy() = 16777114;
    String encoders() = 1;
    ParcelFileDescriptor[] capture(in String[] options) = 2;
}
