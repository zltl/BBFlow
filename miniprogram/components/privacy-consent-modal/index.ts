import {
  completePrivacyAgree,
  completePrivacyDisagree,
  notifyPrivacyExposure,
  openPrivacyPolicy,
  openUserAgreement,
  openWeChatPrivacyContract,
  PrivacyModalHost,
  PrivacyModalOpenOptions,
  registerPrivacyModal,
  unregisterPrivacyModal,
} from '../../utils/privacy';
import { isElderMode } from '../../utils/theme';

Component({
  data: {
    visible: false,
    elderMode: false,
    reasonText: '',
    isWxPrivacy: false,
    canUseAgreeBtn: wx.canIUse('button.open-type.agreePrivacyAuthorization'),
  },

  lifetimes: {
    attached() {
      this.setData({
        elderMode: isElderMode(),
        canUseAgreeBtn: wx.canIUse('button.open-type.agreePrivacyAuthorization'),
      });
      registerPrivacyModal(this as unknown as PrivacyModalHost);
    },
    detached() {
      this.clearAgreeTimer();
      unregisterPrivacyModal(this as unknown as PrivacyModalHost);
    },
  },

  pageLifetimes: {
    show() {
      this.setData({ elderMode: isElderMode() });
      registerPrivacyModal(this as unknown as PrivacyModalHost);
    },
    hide() {
      this.clearAgreeTimer();
    },
  },

  methods: {
    clearAgreeTimer() {
      const self = this as any;
      if (self._agreeTimer) {
        clearTimeout(self._agreeTimer);
        self._agreeTimer = null;
      }
    },

    openPrivacyModal(options: PrivacyModalOpenOptions = {}) {
      const self = this as any;
      this.clearAgreeTimer();
      self._agreeHandled = false;

      this.setData({
        visible: true,
        elderMode: isElderMode(),
        reasonText: options.reason || '',
        isWxPrivacy: Boolean(options.isWxPrivacy),
      });

      if (options.isWxPrivacy) {
        notifyPrivacyExposure();
      }
    },

    closePrivacyModal() {
      this.clearAgreeTimer();
      this.setData({ visible: false });
    },

    noop() {
      // Prevent touch/tap propagation
    },

    onOpenAgreement() {
      openUserAgreement();
    },

    onOpenPrivacy() {
      openPrivacyPolicy();
    },

    onOpenWxContract() {
      openWeChatPrivacyContract();
    },

    onDisagree() {
      this.clearAgreeTimer();
      (this as any)._agreeHandled = false;
      completePrivacyDisagree();
      this.setData({ visible: false });
      this.triggerEvent('disagreed');
    },

    onAgreePrivacy() {
      const self = this as any;
      this.clearAgreeTimer();
      if (self._agreeHandled) return;
      self._agreeHandled = true;

      completePrivacyAgree('agree-btn');
      this.setData({ visible: false });
      this.triggerEvent('agreed');
    },

    onAgreeFallbackTap() {
      const self = this as any;
      if (self._agreeHandled) return;
      this.clearAgreeTimer();
      self._agreeTimer = setTimeout(() => {
        self._agreeTimer = null;
        if (!self._agreeHandled) {
          this.onAgreePrivacy();
        }
      }, 80);
    },
  },
});
