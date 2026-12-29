# The JNI adapter resolves these symbols by name even in an R8 release.
-keep class nelan.internal.mobile.androidvpn.CoreJNI { *; }
