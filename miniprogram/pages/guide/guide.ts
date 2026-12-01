import { isElderMode } from '../../utils/theme';

Page({
  data: {
    elderMode: false,
  },

  onShow() {
    this.setData({ elderMode: isElderMode() });
  },
});
